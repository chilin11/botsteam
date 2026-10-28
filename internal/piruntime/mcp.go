package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

type MCPProbeServer struct {
	ID    string   `json:"id"`
	State string   `json:"state"`
	Tools []string `json:"tools"`
}
type MCPProbeResult struct {
	Servers []MCPProbeServer `json:"servers"`
}

// ProbeMCP starts the actual standalone Pi with the same trusted extension and no
// prompt. It performs native MCP discovery only, in an empty private workspace.
func ProbeMCP(ctx context.Context, piPath, extension string, snapshot json.RawMessage) (*MCPProbeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	root, err := os.MkdirTemp("", "botsteam-mcp-probe-")
	if err != nil {
		return nil, errors.New("create MCP probe workspace failed")
	}
	defer os.RemoveAll(root)
	client, err := NewClient(Config{PiPath: piPath, WorkDir: root, ExtensionPath: extension, MCPSnapshot: snapshot, Env: map[string]string{"BOTSTEAM_MCP_PROBE": "1"}})
	if err != nil {
		return nil, errors.New("prepare native MCP probe failed")
	}
	defer client.Close()
	events := make(chan EventRecord, 16)
	client.SubscribeEvents(events)
	if err := client.Start(ctx); err != nil {
		return nil, errors.New("start native MCP probe failed")
	}
	for {
		select {
		case <-ctx.Done():
			return nil, errors.New("MCP discovery cancelled or timed out; no tool was executed")
		case event, ok := <-events:
			if !ok {
				return nil, errors.New("native MCP discovery ended before returning tools")
			}
			payload := inspectionPayload(event, "botsteam_mcp_probe")
			if len(payload) == 0 {
				continue
			}
			var result MCPProbeResult
			if len(payload) > 128*1024 || json.Unmarshal(payload, &result) != nil || len(result.Servers) == 0 {
				return nil, errors.New("invalid native MCP discovery result")
			}
			if err := client.Close(); err != nil {
				return nil, errors.New("native MCP probe cleanup failed")
			}
			return &result, nil
		}
	}
}
