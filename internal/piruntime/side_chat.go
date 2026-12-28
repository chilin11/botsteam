package piruntime

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
)

var ErrSideChatProof = errors.New("side chat read-only extension not confirmed")

type SideChatReceipt struct {
	RunID     string   `json:"run_id"`
	Challenge string   `json:"challenge"`
	Tools     []string `json:"tools"`
}

type sideChatKey struct{}
type sideChatProof struct {
	mu                              sync.Mutex
	ctx                             context.Context
	runID, challenge                string
	read, consumed, ready, prompted bool
	deadline                        time.Time
}

// Pass this context to the broker before registration. The receipt is bound
// to that registration's RunID, not to a browser-supplied request ID.
func WithSideChatProof(ctx context.Context) context.Context {
	return context.WithValue(ctx, sideChatKey{}, &sideChatProof{ctx: ctx, challenge: rand.Text()})
}

func ConfirmSideChatReady(ctx context.Context, runID string, r SideChatReceipt) bool {
	p, ok := ctx.Value(sideChatKey{}).(*sideChatProof)
	if !ok || ctx.Err() != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.consumed || p.runID == "" || p.runID != runID || p.ctx.Err() != nil || !time.Now().Before(p.deadline) {
		return false
	}
	p.consumed = true
	p.ready = r.RunID == runID && r.Challenge == p.challenge && r.Tools != nil && (p.read && len(r.Tools) == 1 && r.Tools[0] == "read" || !p.read && len(r.Tools) == 0)
	return p.ready
}

func SideChatReady(ctx context.Context, runID string) bool {
	p, ok := ctx.Value(sideChatKey{}).(*sideChatProof)
	if !ok || ctx.Err() != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ready && p.runID == runID && p.ctx.Err() == nil
}

func (p *sideChatProof) checkCommand(cmd string, extra map[string]any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch cmd {
	case "abort", "get_state", "get_session_stats", "get_available_thinking_levels":
		return nil
	case "get_messages":
		if p.prompted {
			return nil
		}
	case "set_model", "set_thinking_level", "set_auto_compaction":
		if !p.prompted {
			return nil
		}
	case "prompt":
		_, text := extra["message"].(string)
		if p.ready && !p.prompted && p.ctx.Err() == nil && time.Now().Before(p.deadline) && text && len(extra) == 1 {
			p.prompted = true
			return nil
		}
	}
	return ErrSideChatProof
}

// Only the two host bridge variables and explicit model selection cross into
// the new process. No task CWD, saved session, tools, or MCP transports.
func NewSideChatClient(ctx context.Context, cfg Config, runID string, read bool) (*Client, error) {
	p, ok := ctx.Value(sideChatKey{}).(*sideChatProof)
	endpoint, err := url.Parse(cfg.Env["BOTSTEAM_BRIDGE_URL"])
	if !ok || ctx.Err() != nil || runID == "" || cfg.ExtensionPath == "" || cfg.ProviderID == "" || cfg.ModelID == "" ||
		core.IsACPProvider(cfg.ProviderID) || cfg.TransportFactory != nil || cfg.Env["BOTSTEAM_RUN_TOKEN"] == "" {
		return nil, ErrSideChatProof
	}
	if err != nil || endpoint.Scheme != "http" || !net.ParseIP(endpoint.Hostname()).IsLoopback() || endpoint.Path != "/api/runtime" ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, ErrSideChatProof
	}
	p.mu.Lock()
	if p.runID != "" {
		p.mu.Unlock()
		return nil, ErrSideChatProof
	}
	p.runID, p.read = runID, read
	p.mu.Unlock()
	enabled := false
	c, err := NewClient(Config{
		PiPath: cfg.PiPath, AgentDir: cfg.AgentDir, ExtensionPath: cfg.ExtensionPath, SystemPrompt: cfg.SystemPrompt,
		ProviderID: cfg.ProviderID, ModelID: cfg.ModelID, ThinkingLevel: cfg.ThinkingLevel,
		AutoCompaction: &enabled, CommandTimeout: cfg.CommandTimeout,
		Env: map[string]string{"BOTSTEAM_BRIDGE_URL": endpoint.String(), "BOTSTEAM_RUN_TOKEN": cfg.Env["BOTSTEAM_RUN_TOKEN"]},
	})
	if err != nil {
		return nil, err
	}
	c.sideChat = p
	c.cfg.WorkDir = filepath.Join(c.tempDir, "cwd")
	if err = os.Mkdir(c.cfg.WorkDir, 0700); err == nil {
		err = os.WriteFile(filepath.Join(c.tempDir, "settings.json"), []byte(`{"cacheWarming":"off","compaction":{"enabled":false},"retry":{"enabled":false}}`), 0600)
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) sideChatEnv(env map[string]string) {
	for k := range env {
		key := strings.ToUpper(k)
		if strings.HasPrefix(key, "BOTSTEAM_SIDE_CHAT") || c.sideChat != nil &&
			(strings.HasPrefix(key, "BOTSTEAM_") || strings.HasPrefix(key, "PI_") || key == "NODE_OPTIONS" || key == "BUN_OPTIONS") {
			delete(env, k)
		}
	}
	if p := c.sideChat; p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.deadline = time.Now().Add(20 * time.Second)
		env["BOTSTEAM_SIDE_CHAT"] = p.runID
		env["BOTSTEAM_SIDE_CHAT_CHALLENGE"] = p.challenge
		if p.read {
			env["BOTSTEAM_SIDE_CHAT_READ"] = "1"
		}
	}
}
