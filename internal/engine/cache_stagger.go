package engine

import (
	"context"
	"sync"
	"time"

	"botsteam/internal/core"
)

// defaultPrefixStaggerCap bounds how long sibling shards wait for the first
// cold-start run to begin streaming and populate the provider prompt cache.
const defaultPrefixStaggerCap = 8 * time.Second

func runToolMode(t *core.Task, remote bool) string {
	switch {
	case t != nil && t.Kind == core.TaskKindReview && remote:
		return "ssh-review"
	case t != nil && t.Kind == core.TaskKindReview:
		return "review"
	case t != nil && t.ReadOnly && remote:
		return "ssh-ro"
	case t != nil && t.ReadOnly:
		return "ro"
	case remote:
		return "ssh"
	default:
		return ""
	}
}

// runCacheKey extends promptCacheKey with toolset mode (read_only / SSH) so
// runs with different tool catalogs do not collide on one provider cache key.
// Ordinary local read-write runs keep the exact promptCacheKey value.
func runCacheKey(emp *core.Employee, system string, t *core.Task, remote bool) string {
	if emp == nil {
		return ""
	}
	mode := runToolMode(t, remote)
	if mode == "" {
		return promptCacheKey(emp, system)
	}
	return "bt-" + shortHash(emp.ID, emp.ProviderID, emp.ModelID, system, mode)
}

// Legacy delegated tasks have no conversation ID. Their siblings may share a
// prefix, but unrelated roots in the project must not share mutable history.
func memberConversationScope(t *core.Task) string {
	if t.ConversationID == "" {
		return "legacy-parent:" + t.ParentID
	}
	return t.ConversationID
}

// sessionAffinity selects the x-session-affinity routing header. Root chats
// keep their persisted conversation session ID. Delegated members share one
// prefix affinity per project, conversation, Bot, model, system and tool mode
// even when concurrent or read-only runs isolate their mutable JSONL history,
// so gateways route sibling shards to the same warm cache backend.
func sessionAffinity(t *core.Task, emp *core.Employee, system string, plan sessionPlan, remote bool, runID string) string {
	if t != nil && t.ParentID != "" && emp != nil {
		mode := runToolMode(t, remote)
		if mode == "" && t.Kind == "" {
			return "bt-w-" + shortHash(t.ProjectID, memberConversationScope(t), emp.ID, emp.ProviderID, emp.ModelID, system)
		}
		return "bt-w-" + shortHash(t.ProjectID, memberConversationScope(t), emp.ID, emp.ProviderID, emp.ModelID, system, t.Kind, mode)
	}
	if plan.dir != "" {
		return plan.id
	}
	return runID
}

// applyRunCacheEnv populates cache-routing and task-mode environment variables
// for one Pi run. Keeping this out of lifecycle.go preserves file-size bounds.
func applyRunCacheEnv(env map[string]string, t *core.Task, emp *core.Employee, system string, plan sessionPlan, remote bool, runID string) {
	env["BOTSTEAM_CACHE_KEY"] = runCacheKey(emp, system, t, remote)
	env["BOTSTEAM_SESSION_AFFINITY"] = sessionAffinity(t, emp, system, plan, remote, runID)
	if t != nil && t.Kind == core.TaskKindReview {
		env["BOTSTEAM_REVIEW_ONLY"] = "1"
	}
	if t != nil && (t.ReadOnly || t.Kind == core.TaskKindReview) {
		env["BOTSTEAM_READ_ONLY"] = "1"
	}
}

type prefixFlight struct {
	ready chan struct{}
	once  sync.Once
}

func (f *prefixFlight) done() { f.once.Do(func() { close(f.ready) }) }

// prefixStagger coordinates concurrent delegated runs that share one cold
// prompt prefix (same project, conversation, Bot, model, system, rules and tool
// mode). The first arrival runs immediately; concurrent siblings wait briefly
// until that leader begins streaming (populating the provider prompt cache),
// exits, cancels or hits the bounded cap. No synthetic warmup call is ever sent.
type prefixStagger struct {
	mu       sync.Mutex
	cap      time.Duration
	now      func() time.Time
	lastWarm map[string]time.Time
	inFlight map[string]*prefixFlight
	runKeys  map[string]string
}

func newPrefixStagger() *prefixStagger {
	return &prefixStagger{
		cap:      defaultPrefixStaggerCap,
		now:      time.Now,
		lastWarm: map[string]time.Time{},
		inFlight: map[string]*prefixFlight{},
		runKeys:  map[string]string{},
	}
}

func prefixStaggerKey(t *core.Task, emp *core.Employee, system, rulesSHA string, remote bool) string {
	if t == nil || t.ParentID == "" || emp == nil || emp.IsACPEmployee() {
		return ""
	}
	return t.ProjectID + "\x00" + memberConversationScope(t) + "\x00" + rulesSHA + "\x00" + runCacheKey(emp, system, t, remote)
}

func (p *prefixStagger) enter(ctx context.Context, runID, key string, window time.Duration) (staggered bool, release func(), err error) {
	noop := func() {}
	if p == nil || key == "" || window <= 0 {
		return false, noop, nil
	}
	p.mu.Lock()
	now := p.now()
	if runID != "" {
		p.runKeys[runID] = key
	}
	if at, ok := p.lastWarm[key]; ok && !at.After(now) && now.Sub(at) < window {
		p.mu.Unlock()
		return false, func() { p.forgetRun(runID) }, nil
	}
	if flight := p.inFlight[key]; flight != nil {
		waitCap := p.cap
		p.mu.Unlock()
		timer := time.NewTimer(waitCap)
		defer timer.Stop()
		select {
		case <-flight.ready:
		case <-timer.C:
		case <-ctx.Done():
			p.forgetRun(runID)
			return false, noop, ctx.Err()
		}
		return true, func() { p.forgetRun(runID) }, nil
	}
	flight := &prefixFlight{ready: make(chan struct{})}
	p.inFlight[key] = flight
	p.mu.Unlock()
	return false, func() {
		p.mu.Lock()
		if runID != "" {
			delete(p.runKeys, runID)
		}
		if p.inFlight[key] == flight {
			delete(p.inFlight, key)
			flight.done()
		}
		p.mu.Unlock()
	}, nil
}

// observeRun marks a run's shared prefix warm as soon as the provider starts
// streaming its assistant response or reports its first model observation.
func (p *prefixStagger) observeRun(runID string) {
	if p == nil || runID == "" {
		return
	}
	p.mu.Lock()
	key := p.runKeys[runID]
	if key != "" {
		now := p.now()
		p.lastWarm[key] = now
		if len(p.lastWarm) > 256 {
			for k, at := range p.lastWarm {
				if now.Sub(at) > cacheWindowMax {
					delete(p.lastWarm, k)
				}
			}
		}
		if f := p.inFlight[key]; f != nil {
			delete(p.inFlight, key)
			f.done()
		}
	}
	p.mu.Unlock()
}

func (p *prefixStagger) forgetRun(runID string) {
	if p == nil || runID == "" {
		return
	}
	p.mu.Lock()
	delete(p.runKeys, runID)
	p.mu.Unlock()
}

func (e *Engine) waitPrefixWarm(ctx context.Context, t *core.Task, emp *core.Employee, system, rulesSHA string, remote bool, runID string) (func(), error) {
	if e == nil || e.prefixStagger == nil {
		return func() {}, nil
	}
	key := prefixStaggerKey(t, emp, system, rulesSHA, remote)
	if key == "" {
		return func() {}, nil
	}
	window := e.cacheWindows.window(cacheModelKey(emp), time.Now())
	_, release, err := e.prefixStagger.enter(ctx, runID, key, window)
	return release, err
}
