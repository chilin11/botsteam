package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestLeaderReceivesRealDirectoryAndUnknownIDsExplainRecovery(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	configureTestRoster(t, s)
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi"})
	defer e.Close(ctx)
	p, _ := s.GetProject(ctx, "proj_botsteam")
	emp, _ := s.GetEmployee(ctx, "bot_leader")
	task := &core.Task{ID: "team-task", ProjectID: p.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeLeader, Title: "Call frontend"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	prompt, _, _, err := e.assemble(ctx, task, p, emp, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt.context, `"team_directory"`) || !strings.Contains(prompt.context, `"id":"bot_frontend"`) || !strings.Contains(prompt.context, `"id":"bot_tester"`) {
		t.Fatal("Leader cannot discover actual IDs", prompt.context)
	}
	for _, want := range []string{"体验验收标准；不决定系统架构", "异常恢复契约；不替用户决定操作流程", "独立复现", "不重跑已覆盖的检查"} {
		if !strings.Contains(prompt.context, want) {
			t.Errorf("specialist routing cue missing from the actual task context: %q", want)
		}
	}
	if strings.Contains(prompt.system, `"id":"bot_frontend"`) {
		t.Fatal("dynamic roster entered fixed system prompt")
	}
	result, err := e.RuntimeTool(ctx, task.ID, "team_list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), `"can_delegate":true`) || strings.Contains(string(raw), "apiKey") {
		t.Fatal(string(raw))
	}
	for _, directory := range []string{prompt.context, string(raw)} {
		for _, want := range []string{`"id":"bot_frontend","name":"前端","role":"frontend","level":"senior"`, `"id":"bot_backend_senior","name":"后端","role":"backend","level":"senior"`} {
			if !strings.Contains(directory, want) {
				t.Errorf("directory did not keep the preset name separate from routing metadata: %s", want)
			}
		}
	}
	_, err = e.RuntimeTool(ctx, task.ID, "delegate_task", json.RawMessage(`{"assigned_employee_id":"frontend","title":"page","description":"new page"}`))
	if err == nil || !strings.Contains(err.Error(), "bot_frontend") || !strings.Contains(err.Error(), "team_list") {
		t.Fatal("missing target offers no recovery", err)
	}
	_, err = e.RuntimeTool(ctx, task.ID, "delegate_task", json.RawMessage(`{"assigned_employee_id":"bot_leader","title":"page","description":"new page"}`))
	if err == nil {
		t.Fatal("recursive Leader target accepted")
	}
}
func TestLargeToolEventsRemainValidAndExcludeFileContents(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_start", "toolName": "write", "toolCallId": "id", "args": map[string]any{"path": "index.html", "content": strings.Repeat("secret body", 9000)}})
	payload := toolEventPayload(raw)
	if !json.Valid([]byte(payload)) || !strings.Contains(payload, `"path":"index.html"`) || strings.Contains(payload, "secret body") || len(payload) > 8192 {
		t.Fatal("invalid or oversized tool envelope", len(payload))
	}
}

func TestEscapedToolEventsStayWithinAggregateLimit(t *testing.T) {
	args := map[string]string{}
	for _, key := range []string{"path", "command", "assigned_employee_id", "title", "plugin_id", "tool", "task_id", "query"} {
		args[key] = strings.Repeat("<\x00", 5000)
	}
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": strings.Repeat("<", 10000), "toolCallId": "call-1", "args": args, "isError": true, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("<\x00", 10000)}}}})
	payload := toolEventPayload(raw)
	if !json.Valid([]byte(payload)) || len(payload) > 8192 || !strings.Contains(payload, `"isError":true`) || !strings.Contains(payload, `"toolCallId":"call-1"`) {
		t.Fatal("invalid aggregate limit", len(payload))
	}
}

func TestBrowserToolEventsExcludePageDataAndSensitiveInput(t *testing.T) {
	for _, name := range []string{"Browser", "BrowserPreview"} {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": name, "toolCallId": "browser-call", "args": map[string]any{"action": "fill", "text": "PRIVATE INPUT", "expression": "PRIVATE SCRIPT", "url": "PRIVATE URL"}, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": "PRIVATE PAGE AX HTML CONSOLE"}, map[string]any{"type": "image", "data": "PRIVATE IMAGE"}}}})
		payload := toolEventPayload(raw)
		if !json.Valid([]byte(payload)) || strings.Contains(payload, "PRIVATE") || !strings.Contains(payload, `"toolCallId":"browser-call"`) {
			t.Fatalf("Browser data persisted: %s", payload)
		}
	}
}

func TestTeamWebCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name, provider, mode        string
		remote, workspace, disabled bool
		runtime, search, browser    string
	}{
		{"local Pi", "pi", "", false, true, false, "pi", "host", "panel_if_online"},
		{"Pi without workspace", "pi", "", false, false, false, "pi", "host", "none"},
		{"Pi role disabled", "pi", "", false, true, true, "pi", "host", "none"},
		{"SSH Pi", "pi", "", true, false, false, "pi_ssh", "host", "panel_if_online"},
		{"local ACP panel", core.ACPProviderID, "panel", false, true, false, "antigravity", "native", "panel"},
		{"local ACP headless", core.ACPProviderID, "headless", false, true, false, "antigravity", "native", "headless"},
		{"ACP role disabled", core.ACPProviderID, "panel", false, true, true, "antigravity", "native", "none"},
		{"SSH ACP", core.ACPProviderID, "", true, false, false, "antigravity_ssh_mcp", "none", "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &Engine{opts: Options{ACPBrowserMode: func() string {
				if tc.remote || tc.disabled || tc.provider != core.ACPProviderID {
					t.Fatal("unexpected ACP browser probe")
				}
				return tc.mode
			}}}
			row := core.Employee{ID: "test", Role: "researcher", ProviderID: tc.provider, ModelID: "m"}
			if tc.disabled {
				row.ToolCapabilities = []string{"files"}
			}
			members := e.teamMembersFromRows(delegationRoutes{remote: tc.remote, browserWorkspace: tc.workspace, acp: true}, []core.Employee{row})
			if len(members) != 1 || members[0].ToolRuntime != tc.runtime || members[0].WebSearch != tc.search || members[0].BrowserRuntime != tc.browser {
				t.Fatalf("members: %+v", members)
			}
		})
	}
}
