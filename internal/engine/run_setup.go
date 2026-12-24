package engine

import (
	"context"
	"encoding/json"
	"errors"

	"botsteam/internal/piruntime"
)

// RunSetup binds a task-scoped extension/environment. Cleanup runs after the process exits.
type RunSetup struct {
	ExtensionPath        string
	WorkDir              string // private local CWD when project tools execute over SSH
	Env                  map[string]string
	MCPSnapshot          json.RawMessage
	ACPCoordinatorSocket string                                                `json:"-"` // host-owned, only for this root ACP Leader Run
	ACPDeliverySocket    string                                                `json:"-"` // read-only, bound to this member's declared upstream tasks
	ACPBrowserDisabled   bool                                                  `json:"-"`
	ACPHostShellSocket   string                                                `json:"-"`
	ACPBrowserSocket     string                                                `json:"-"` // local ACP Run: this chat's Browser panel page (botsteam-browser)
	ACPFileDiff          func(path, before, after string, existed bool) string `json:"-"`
	Cleanup              func()
	// SSH targets use the SAME local Client and model configuration. The factory
	// binds remote tools without exporting Provider credentials. RemoteEpoch and
	// CleanupProof fence and confirm the remote Shell session. RemoteFence, when
	// set, returns the CURRENT fence: a lost connection may be replaced by a new
	// tool session after the old one's cleanup receipt was confirmed.
	ClientFactory func(piruntime.Config) (*piruntime.Client, error)
	RemoteEpoch   string
	RemoteFence   func() string
	RemoteReady   func() // unlock SSH MCP calls only after the running fence is durable
	CleanupProof  func(context.Context) (json.RawMessage, error)
}

// remoteFence is the fence to settle: the current one after any rebind.
func (s RunSetup) remoteFence() string {
	if s.RemoteFence != nil {
		if fence := s.RemoteFence(); fence != "" {
			return fence
		}
	}
	return s.RemoteEpoch
}

func (s RunSetup) remoteClient(config piruntime.Config) (*piruntime.Client, error) {
	if s.ClientFactory == nil || s.RemoteEpoch == "" {
		return nil, errors.New("remote SSH transport unavailable for this Run; no local fallback")
	}
	return s.ClientFactory(config)
}

func (e *Engine) markRemoteReady(ctx context.Context, runID string, setup RunSetup) error {
	if err := e.store.SetRemoteExecutionState(ctx, runID, setup.RemoteEpoch, "running", nil); err != nil {
		return err
	}
	if setup.RemoteReady != nil {
		setup.RemoteReady()
	}
	return nil
}
