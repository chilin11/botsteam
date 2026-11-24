package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// ErrCleanupUnknown means callers MUST retain execution leases/quarantine.
var ErrCleanupUnknown = errors.New("Pi process cleanup not positively confirmed")

// ProcessTransport is a single-use supervised Pi JSONL stream. Stop must wait
// for a positively fenced cleanup receipt; an EOF/SSH close is not proof.
type ProcessTransport interface {
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stop(context.Context) error
	Wait() error
}
type TransportFactory func(context.Context, Config, io.Writer) (ProcessTransport, error)

// UIRequest is an extension UI request, not an authorization for bridge tools.
type UIRequest struct {
	ID      string `json:"id"`
	Method  string `json:"method"`
	Title   string `json:"title"`
	Message string `json:"message"`
}

// Config configures a fresh Pi subprocess. AgentDir is an explicitly selected
// read-only template; every client gets a private writable snapshot, removed by Close.
type Config struct {
	// TransportFactory bypasses ALL local paths/config snapshots/process setup.
	// The factory owns remote isolation, credentials, launch and cleanup proof.
	TransportFactory TransportFactory

	PiPath         string
	WorkDir        string
	AgentDir       string
	SystemPrompt   string // immutable per-client snapshot; no task/project/run metadata
	ExtensionPath  string
	ProviderID     string
	ModelID        string
	ThinkingLevel  string
	AutoCompaction *bool           // optional per-run override in the private settings snapshot
	MCPSnapshot    json.RawMessage // Go-owned explicit project configuration; private per-run file
	TransientRetry bool            // bounded native Pi retries in this run's private settings only
	// Codemode loads Pi's built-in codemode extension (--no-extensions skips it)
	// and tells control.ts to activate it; nested calls keep per-call hooks.
	Codemode bool
	// SessionDir+SessionID persist one Pi session on disk (private 0700 dir) so a
	// later client can resume it with the same history and prompt-cache prefix.
	// Empty keeps the default ephemeral --no-session run.
	SessionDir string
	SessionID  string
	// SessionFile resumes an exact private file, bypassing Pi's CWD-scoped ID
	// lookup when a directoryless chat uses a different temporary CWD each run.
	SessionFile     string
	Env             map[string]string
	ApprovalHandler func(context.Context, UIRequest) (bool, error)
	CommandTimeout  time.Duration // defaults to 30 seconds, including writes
	ApprovalTimeout time.Duration // defaults to 30 seconds
}

// ModelInfo identifies both halves of a provider/model pair.
type ModelInfo struct {
	ID                      string             `json:"id"`
	Name                    string             `json:"name,omitempty"`
	Provider                string             `json:"provider,omitempty"`
	Reasoning               bool               `json:"reasoning"`
	ContextWindow           int                `json:"contextWindow,omitempty"`
	MaxTokens               int                `json:"maxTokens,omitempty"`
	ThinkingLevelMap        map[string]*string `json:"thinkingLevelMap,omitempty"`
	DefaultThinkingLevel    string             `json:"defaultThinkingLevel,omitempty"`
	SupportedThinkingLevels []string           `json:"supportedThinkingLevels,omitempty"`
}

type State struct {
	Model                 ModelInfo `json:"model"`
	ThinkingLevel         string    `json:"thinkingLevel"`
	IsScoped              bool      `json:"isScoped"`
	SessionID             string    `json:"sessionId,omitempty"`
	AutoCompactionEnabled bool      `json:"autoCompactionEnabled,omitempty"`
}

// EffectiveSettings contains confirmed settings, never a failed-set fallback.
type EffectiveSettings struct {
	ProviderID    string   `json:"provider_id"`
	ModelID       string   `json:"model_id"`
	ThinkingLevel string   `json:"thinking_level"`
	Supported     []string `json:"supported_thinking_levels"`
	Clamped       bool     `json:"clamped"`
}

type EventRecord struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Command   string          `json:"command,omitempty"`
	Success   bool            `json:"success,omitempty"`
	Error     string          `json:"error,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Raw       []byte          `json:"-"`
	Timestamp time.Time       `json:"timestamp"`
}

type commandEnvelope struct {
	ID    string `json:"id,omitempty"`
	Type  string `json:"type"`
	Extra map[string]any
}

func (c commandEnvelope) MarshalJSON() ([]byte, error) {
	m := make(map[string]any, len(c.Extra)+2)
	for k, v := range c.Extra {
		m[k] = v
	}
	if c.ID != "" {
		m["id"] = c.ID
	}
	m["type"] = c.Type
	return json.Marshal(m)
}

// ContextUsage tracks token consumption and percentage within the active model's context window.
type ContextUsage struct {
	Tokens        *int     `json:"tokens"`
	ContextWindow int      `json:"contextWindow"`
	Percent       *float64 `json:"percent"`
}

// TokenCounts breaks down usage across input, output, and caching.
type TokenCounts struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Total      int `json:"total"`
}

// SessionStats represents the complete session metrics returned by Pi's get_session_stats.
type SessionStats struct {
	SessionID    string        `json:"sessionId,omitempty"`
	Tokens       TokenCounts   `json:"tokens"`
	Cost         float64       `json:"cost"`
	ContextUsage *ContextUsage `json:"contextUsage,omitempty"`
}

// CompactResult contains metrics returned by Pi's native compact RPC command.
type CompactResult struct {
	Summary              string `json:"summary"`
	FirstKeptEntryID     string `json:"firstKeptEntryId"`
	TokensBefore         int    `json:"tokensBefore"`
	EstimatedTokensAfter int    `json:"estimatedTokensAfter"`
}
