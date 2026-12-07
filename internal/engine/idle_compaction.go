package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

const (
	defaultIdleCompactionLead = 2 * time.Minute
	idleCompactionFile        = "idle-compaction.json"
)

// IdleCompactionConfig controls opt-in idle compaction before prompt cache expiry.
// Disabled by default because it issues a background compaction request.
type IdleCompactionConfig struct {
	Enabled     bool `json:"enabled"`
	LeadSeconds int  `json:"lead_seconds"`
}

func (c IdleCompactionConfig) normalized() IdleCompactionConfig {
	if c.LeadSeconds <= 0 {
		c.LeadSeconds = int(defaultIdleCompactionLead.Seconds())
	}
	if c.LeadSeconds < 30 {
		c.LeadSeconds = 30
	}
	if c.LeadSeconds > 1800 {
		c.LeadSeconds = 1800
	}
	return c
}

type idleCompactionState struct {
	mu        sync.Mutex
	path      string
	loaded    bool
	cfg       IdleCompactionConfig
	attempted map[string]bool // root task IDs already attempted while idle
}

func newIdleCompactionState(sessionDir string) *idleCompactionState {
	s := &idleCompactionState{
		cfg:       IdleCompactionConfig{Enabled: false, LeadSeconds: int(defaultIdleCompactionLead.Seconds())},
		attempted: map[string]bool{},
	}
	if sessionDir != "" {
		s.path = filepath.Join(sessionDir, idleCompactionFile)
	}
	return s
}

func (s *idleCompactionState) loadLocked() {
	if s.loaded || s.path == "" {
		return
	}
	s.loaded = true
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var cfg IdleCompactionConfig
	if json.Unmarshal(raw, &cfg) == nil {
		s.cfg = cfg.normalized()
	}
}

func (s *idleCompactionState) get() IdleCompactionConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.cfg
}

func (s *idleCompactionState) set(cfg IdleCompactionConfig) error {
	cfg = cfg.normalized()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loaded = true
	s.cfg = cfg
	if s.path == "" {
		return nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".idle-compact-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Close()
	} else {
		tmp.Close()
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

func (s *idleCompactionState) markAttempted(taskID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempted[taskID] {
		return false
	}
	if len(s.attempted) > 512 {
		s.attempted = map[string]bool{}
	}
	s.attempted[taskID] = true
	return true
}

// IdleCompactionConfig returns the current opt-in idle compaction setting.
func (e *Engine) IdleCompactionConfig() IdleCompactionConfig {
	if e.idleCompact == nil {
		return IdleCompactionConfig{LeadSeconds: int(defaultIdleCompactionLead.Seconds())}
	}
	return e.idleCompact.get()
}

// SetIdleCompactionConfig updates the opt-in idle compaction setting.
func (e *Engine) SetIdleCompactionConfig(cfg IdleCompactionConfig) (IdleCompactionConfig, error) {
	if e.idleCompact == nil {
		return cfg.normalized(), nil
	}
	if err := e.idleCompact.set(cfg); err != nil {
		return IdleCompactionConfig{}, err
	}
	return e.idleCompact.get(), nil
}

// IdleCompactionDue evaluates whether a settled root task is eligible for
// pre-expiry idle compaction at time now.
func (e *Engine) IdleCompactionDue(ctx context.Context, taskID string, now time.Time) (bool, string) {
	cfg := e.IdleCompactionConfig()
	if !cfg.Enabled {
		return false, "disabled"
	}
	e.mu.Lock()
	t, p, emp, plan, _, err := e.idleContextLocked(ctx, taskID)
	hasQuestions := len(e.questions) > 0
	e.mu.Unlock()
	if err != nil {
		return false, err.Error()
	}
	if hasQuestions {
		return false, "pending_questions"
	}
	if emp == nil || !emp.AutoCompact {
		return false, "auto_compact_disabled"
	}
	if emp.IsACPEmployee() && (remoteProject(p) || core.IsDirectorylessProject(p)) {
		return false, "acp_unsupported"
	}
	if plan.marker.ACPCompactedSession != "" && plan.marker.ACPCompactedSession == plan.marker.ACPSessionID {
		return false, "already_compacted"
	}
	raw, err := e.store.LatestContextUsage(ctx, t.ID)
	if err != nil || len(raw) == 0 {
		return false, "usage_unknown"
	}
	var stats piruntime.SessionStats
	if json.Unmarshal(raw, &stats) != nil || stats.ContextUsage == nil || stats.ContextUsage.Percent == nil || stats.ContextUsage.Tokens == nil || *stats.ContextUsage.Tokens <= 0 {
		return false, "usage_unknown"
	}
	if *stats.ContextUsage.Percent < compactThreshold(emp) {
		return false, "below_threshold"
	}
	window := e.cacheWindows.window(cacheModelKey(emp), now)
	if window <= 0 {
		return false, "no_cache_window"
	}
	lastUsed, ok := plan.lastUsed()
	if !ok {
		lastUsed = t.UpdatedAt
	}
	idleFor := now.Sub(lastUsed)
	lead := time.Duration(cfg.LeadSeconds) * time.Second
	triggerAt := window - lead
	if triggerAt < time.Minute {
		triggerAt = time.Minute
	}
	if idleFor < triggerAt {
		return false, "too_early"
	}
	if idleFor >= window {
		return false, "cache_expired"
	}
	return true, "due"
}

// SweepIdleCompactions checks settled latest root tasks across projects and
// compacts eligible sessions once right before their prompt cache expires.
func (e *Engine) SweepIdleCompactions(ctx context.Context, now time.Time) int {
	if !e.IdleCompactionConfig().Enabled {
		return 0
	}
	projects, err := e.store.ListProjects(ctx)
	if err != nil {
		return 0
	}
	compacted := 0
	for i := range projects {
		tasks, err := e.store.ListTasksByProject(ctx, projects[i].ID)
		if err != nil {
			continue
		}
		latest := map[string]*core.Task{}
		for j := range tasks {
			t := &tasks[j]
			if t.ParentID != "" || t.Kind != "" || !store.Terminal(t.Status) {
				continue
			}
			key := string(t.Channel) + ":" + t.ConversationID
			if t.Channel == core.ChannelDirect {
				key = "direct:" + t.AssignedEmployeeID
			}
			prev := latest[key]
			if prev == nil || t.CreatedAt.After(prev.CreatedAt) || (t.CreatedAt.Equal(prev.CreatedAt) && t.ID > prev.ID) {
				latest[key] = t
			}
		}
		for _, t := range latest {
			if ctx.Err() != nil {
				return compacted
			}
			due, _ := e.IdleCompactionDue(ctx, t.ID, now)
			if !due || !e.idleCompact.markAttempted(t.ID) {
				continue
			}
			compactCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			_, err := e.compactIdleTask(compactCtx, t.ID, "", "idle")
			cancel()
			if err == nil {
				compacted++
			}
		}
	}
	return compacted
}
