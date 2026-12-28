package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/store"
)

func TestToolAuditSecretsAreProjectedBeforeSQLite(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pem := `-----BEGIN PRIVATE KEY-----\n` + strings.Repeat("header-padding", 150) + `\nPRIVATE_TAIL_SENTINEL\n-----END PRIVATE KEY-----`
	resultJSON := `{"error":{"credentials":{"nested":["ERROR_CREDENTIAL_SENTINEL"]},"privateKey":["KEY_VALUE_SENTINEL"],"message":"readable failure"}}`
	events := []map[string]any{
		{"type": "tool_execution_start", "toolName": "bash", "toolCallId": "cookie-call", "args": map[string]string{"command": "Cookie: first=FIRST_COOKIE_SENTINEL; second=SECOND_COOKIE_SENTINEL\nnext line"}},
		{"type": "tool_execution_end", "toolName": "bash", "toolCallId": "key-call", "args": map[string]string{"path": "example/" + pem}, "result": map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": "Set-Cookie: foo=RESPONSE_COOKIE_SENTINEL; Path=/\n-----BEGIN OPENSSH PRIVATE KEY-----\n"}, map[string]string{"type": "text", "text": "PEM_BODY_SENTINEL\n-----END OPENSSH PRIVATE KEY-----\nvisible tail"}}}},
		{"type": "tool_execution_end", "toolName": "bash", "toolCallId": "structured-call", "result": map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": resultJSON}}}},
	}
	for _, event := range events {
		raw, _ := json.Marshal(event)
		if _, err = db.RecordEvent(ctx, "audit-task", "audit-run", event["type"].(string), toolEventPayload(raw)); err != nil {
			t.Fatal(err)
		}
	}
	persisted, err := db.ListEvents(ctx, "audit-task", 0, 10)
	if err != nil || len(persisted) != len(events) {
		t.Fatal("event persistence", len(persisted), err)
	}
	for _, row := range persisted {
		if strings.Contains(row.Payload, "_SENTINEL") || !strings.Contains(row.Payload, "[redacted]") {
			t.Fatalf("unsafe or missing redaction: event %d", row.ID)
		}
	}
	if !strings.Contains(persisted[2].Payload, "readable failure") {
		t.Fatal("non-sensitive diagnostic lost")
	}
}

func TestToolEventObservedChangesWhitelist(t *testing.T) {
	for _, tc := range []struct {
		name, details string
		failed, want  bool
	}{
		{"write", `{"changes":{"added":3,"removed":1},"diff":"PRIVATE PATCH","patch":"PRIVATE PATCH"}`, false, true},
		{"edit", `{"changes":{"added":0,"removed":0}}`, false, true},
		{"edit", `{"diff":"+PRIVATE PATCH"}`, false, false},
		{"edit", `{"changes":{"added":3,"removed":1}}`, true, false},
		{"read", `{"changes":{"added":3,"removed":1}}`, false, false},
		{"write", `{"changes":{"added":-1,"removed":1}}`, false, false},
		{"write", `{"changes":{"added":1.5,"removed":1}}`, false, false},
		{"write", `{"changes":{"added":"3","removed":1}}`, false, false},
		{"write", `{"changes":{"added":3}}`, false, false},
		{"write", `{"changes":{"added":null,"removed":0}}`, false, false},
	} {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": tc.name, "toolCallId": "call", "args": map[string]any{"path": "src/real.go", "content": "PRIVATE BODY", "changes": map[string]int{"added": 999, "removed": 999}}, "isError": tc.failed, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": "PRIVATE BODY"}}, "details": json.RawMessage(tc.details)}})
		payload := toolEventPayload(raw)
		var out map[string]json.RawMessage
		if err := json.Unmarshal([]byte(payload), &out); err != nil {
			t.Fatal(err)
		}
		if _, ok := out["changes"]; ok != tc.want || strings.Contains(payload, "PRIVATE") || strings.Contains(payload, "999") {
			t.Fatalf("%+v: %s", tc, payload)
		}
	}
	payload := toolEventPayload([]byte(`{"type":"tool_execution_start","toolName":"write","result":{"details":{"changes":{"added":1,"removed":1}}}}`))
	if strings.Contains(payload, `"changes"`) {
		t.Fatal("start event advertised successful counts", payload)
	}
	payload = toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"write","result":{"isError":true,"details":{"changes":{"added":1,"removed":1}}}}`))
	if strings.Contains(payload, `"changes"`) || !strings.Contains(payload, `"isError":true`) {
		t.Fatal("nested failure lost", payload)
	}
}

func TestShellToolEventRealMetadataAndBoundedRedaction(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": "bash", "toolCallId": "shell-call", "args": map[string]string{"command": "API_KEY=fixture-command-secret curl --token private-token " + strings.Repeat("x", 1500)}, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": "password=fixture-output-secret\n" + strings.Repeat("中", 3000)}}, "structuredContent": map[string]any{"exit_code": 7, "truncated": true, "output": "PRIVATE FULL LOG", "private": "PRIVATE"}, "details": map[string]any{"fullOutputPath": "PRIVATE"}}})
	payload := toolEventPayload(raw)
	var out struct {
		ExitCode         *int   `json:"exitCode"`
		IsError          bool   `json:"isError"`
		OutputTruncated  bool   `json:"outputTruncated"`
		CommandTruncated bool   `json:"commandTruncated"`
		Summary          string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(payload), &out); err != nil {
		t.Fatal(err)
	}
	if out.ExitCode == nil || *out.ExitCode != 7 || !out.IsError || !out.OutputTruncated || !out.CommandTruncated || len(payload) > 8192 || !strings.Contains(out.Summary, "[bounded]") {
		t.Fatal(payload)
	}
	for _, secret := range []string{"fixture-command-secret", "private-token", "fixture-output-secret", "PRIVATE"} {
		if strings.Contains(payload, secret) {
			t.Fatalf("persisted %q: %s", secret, payload)
		}
	}
	for _, result := range []string{`{}`, `{"structuredContent":{"exit_code":null}}`, `{"structuredContent":{"exit_code":"0"}}`, `{"content":[{"type":"text","text":"Command exited with code 0"}]}`} {
		payload = toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"bash","result":` + result + `}`))
		if strings.Contains(payload, `"exitCode"`) {
			t.Fatal("invented exit code", payload)
		}
	}
	payload = toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"bash","result":{"structuredContent":{"exit_code":0}}}`))
	if !strings.Contains(payload, `"exitCode":0`) {
		t.Fatal("lost actual zero exit code", payload)
	}
}

func TestToolEventLongPathPreservesFilename(t *testing.T) {
	path := "src/" + strings.Repeat("长目录/", 400) + "recognizable-file.ts"
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_start", "toolName": "edit", "args": map[string]string{"path": path}})
	payload := toolEventPayload(raw)
	var out struct {
		Args map[string]string `json:"args"`
	}
	if err := json.Unmarshal([]byte(payload), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Args["path"]) > 1024 || !strings.HasSuffix(out.Args["path"], "recognizable-file.ts") || !strings.Contains(out.Args["path"], "[bounded]") {
		t.Fatal("long path lost its filename", payload)
	}
}

func TestSearchToolEventPreservesBoundedIdentifyingArgs(t *testing.T) {
	for _, name := range []string{"grep", "find"} {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_start", "toolName": name, "args": map[string]string{"path": "src", "pattern": "api_key=fixture-secret " + strings.Repeat("needle", 300), "glob": "**/*.go", "content": "PRIVATE BODY", "expression": "PRIVATE EXPRESSION"}})
		payload := toolEventPayload(raw)
		var out struct {
			Args map[string]string `json:"args"`
		}
		if err := json.Unmarshal([]byte(payload), &out); err != nil {
			t.Fatal(err)
		}
		if out.Args["path"] != "src" || out.Args["glob"] != "**/*.go" || len(out.Args["pattern"]) > 1024 || !strings.Contains(out.Args["pattern"], "[redacted]") || !strings.Contains(out.Args["pattern"], "[bounded]") {
			t.Fatal("search metadata missing or unbounded", payload)
		}
		if strings.Contains(payload, "fixture-secret") || strings.Contains(payload, "PRIVATE") {
			t.Fatal("private non-whitelisted data was persisted", payload)
		}
	}
}

// Under codemode, read declares an output schema and its structuredContent is
// the file text (a JSON string). That must not invalidate the whole event or
// leak the body; bash keeps its object exit code.
func TestToolEventToleratesNonObjectStructuredContent(t *testing.T) {
	raw := `{"type":"tool_execution_end","toolName":"read","toolCallId":"cm-1/2","args":{"path":"out.txt"},"result":{"content":[{"type":"text","text":"PRIVATE BODY"}],"structuredContent":"PRIVATE BODY","details":"x"}}`
	got := toolEventPayload([]byte(raw))
	if strings.Contains(got, "invalid_tool_event") || strings.Contains(got, "PRIVATE BODY") || !strings.Contains(got, `"toolCallId":"cm-1/2"`) || !strings.Contains(got, `"path":"out.txt"`) {
		t.Fatalf("nested read event: %s", got)
	}
	shell := toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"bash","toolCallId":"c","args":{"command":"false"},"result":{"content":[],"structuredContent":{"exit_code":1}}}`))
	var out map[string]any
	if json.Unmarshal([]byte(shell), &out) != nil || out["exitCode"] != float64(1) || out["isError"] != true {
		t.Fatalf("bash exit code lost: %s", shell)
	}
}

// codemode output may contain file text or memory returned to the script; it
// must not be mirrored into the public execution stream.
func TestCodemodeToolEventKeepsScriptOutputPrivate(t *testing.T) {
	got := toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"codemode","toolCallId":"cm-1","args":{"code":"return await tools.read({path:'a'})"},"result":{"content":[{"type":"text","text":"Script completed\nPRIVATE BODY"}]}}`))
	if strings.Contains(got, "PRIVATE BODY") || strings.Contains(got, "tools.read") || !strings.Contains(got, `"toolName":"codemode"`) {
		t.Fatalf("codemode event leaked script or output: %s", got)
	}
}

func TestShellEventUsesAvailableSpace(t *testing.T) {
	command, output := strings.Repeat("x", 2300), "literal [bounded] "+strings.Repeat("中", 1200)
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": "bash", "args": map[string]string{"command": command}, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": output}}}})
	payload := toolEventPayload(raw)
	if len(payload) > 8192 || !strings.Contains(payload, command) || !strings.Contains(payload, output) || strings.Contains(payload, `Truncated":true`) {
		t.Fatalf("unexpected command preview: %d bytes", len(payload))
	}
}

func TestRunLogToolEventNeverExportsHandleOrSearch(t *testing.T) {
	for _, tool := range []string{"bash", "powershell", "task_wait", "task_stop", "read", "grep", "write", "find"} {
		for _, kind := range []string{"tool_execution_start", "tool_execution_end"} {
			event := map[string]any{"type": kind, "toolName": tool, "toolCallId": "call", "args": map[string]string{"file_path": "btlog://private-id", "pattern": "private-query"}, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": "private-output"}}}}
			raw, _ := json.Marshal(event)
			if got := toolEventPayload(raw); strings.Contains(got, "btlog://") || strings.Contains(got, "private-") {
				t.Fatal(got)
			}
		}
	}
	payload := toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"bash","args":{"command":"echo ok"},"result":{"content":[{"type":"text","text":"private-output"}],"structuredContent":{"job_id":"j","run_log":true,"exit_code":2,"truncated":true}}}`))
	if strings.Contains(payload, "private-output") || !strings.Contains(payload, `"exitCode":2`) || !strings.Contains(payload, `"outputTruncated":true`) {
		t.Fatal(payload)
	}
}

func TestBrowserToolResultFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"Browser", "private"}, {"BrowserPreview", "private"}, {"headless_browser", "private"}, {"antigravity", "private"}, {"call_mcp_tool", "private"}, {"mcp_custom_read", "private"},
		{"bash", `{"action": "evaluate", "value": "private"}`}, {"bash", `{"action":"navigate","url":"private`}, {"other", `{"snapshot":"private"}`}, {"unknown", `{"text":"{\"value\": \"private\"}"}`},
	} {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": tc.name, "toolCallId": "b1", "result": map[string]any{"content": []map[string]string{{"type": "text", "text": tc.text}}}})
		if got := toolEventPayload(raw); strings.Contains(got, "private") || !strings.Contains(got, `"summary":""`) || !strings.Contains(got, `"toolCallId":"b1"`) {
			t.Errorf("%s: %s", tc.name, got)
		}
	}
}

func TestBrowserActivityProtectsPreviewCapabilities(t *testing.T) {
	for _, kind := range []string{"tool_execution_start", "tool_execution_end"} {
		check := func(name string, args map[string]string, want string) {
			t.Helper()
			raw, _ := json.Marshal(map[string]any{"type": kind, "toolName": name, "toolCallId": "call", "isError": kind == "tool_execution_end", "args": args, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": "PRIVATE rejected navigation"}}}})
			payload := toolEventPayload(raw)
			var event struct {
				Args     json.RawMessage
				ToolName string
				Type     string
			}
			if json.Unmarshal([]byte(payload), &event) != nil || event.ToolName != name || event.Type != kind || strings.Contains(payload, "PRIVATE") || string(event.Args) != want {
				t.Fatalf("%s %s: %s", kind, name, payload)
			}
		}
		for _, path := range []string{"/preview/p/PRIVATE/a", "/preview/wt/p/b/1/2/PRIVATE/file", "/%70review/p/PRIVATE/file", "/%2570review/p/PRIVATE/file"} {
			for _, name := range []string{"Browser", "headless_browser"} {
				check(name, map[string]string{"action": "navigate", "url": "http://localhost:9000" + path, "command": "PRIVATE", "path": path}, `{"action":"navigate","url":"http://localhost:9000"}`)
			}
		}
		for _, path := range []string{"http://localhost/preview/p/PRIVATE/file", "preview/wt/p/b/1/2/PRIVATE/file", "/preview/p/PRIVATE/file", `C:\PRIVATE\index.html`, "../PRIVATE", "site/../PRIVATE", "site/%70review/PRIVATE", "site/page?PRIVATE", "site/PRIVATE\n.html", ".git/config", ".env", ".ssh/id_ed25519"} {
			check("BrowserPreview", map[string]string{"path": path}, `{}`)
		}
		check("BrowserPreview", map[string]string{"path": "site/index.html", "command": "PRIVATE"}, `{"path":"site/index.html"}`)
		check("Browser", map[string]string{"action": "/preview/p/PRIVATE/file", "url": "https://user:PRIVATE@example.org/docs?PRIVATE#PRIVATE"}, `{"url":"https://example.org/docs"}`)
		check("headless_browser", map[string]string{"action": "unknown_PRIVATE", "url": "https://example.org/docs"}, `{"url":"https://example.org/docs"}`)
		for _, name := range []string{"antigravity", "mcp_custom_lookup", "call_mcp_tool"} {
			check(name, map[string]string{"command": "PRIVATE", "path": "PRIVATE", "serverName": "botsteam-host-shell", "toolName": "HostShell"}, `{}`)
		}
	}
}

func TestToolFailureCategoriesAreRedacted(t *testing.T) {
	for _, tc := range []struct{ tool, text, code string }{
		{"grep", "Error: invalid_arguments (offset_only_for_logs): offset. PRIVATE", "search_options"},
		{"read", "ENOENT: PRIVATE", "file_unavailable"},
		{"edit", "Could not find the exact text PRIVATE", "edit_mismatch"},
		{"task_result", "only a declared and completed upstream delivery can be read here", "task_scope"},
		{"task_result", "reply_offset exceeds reply length; PRIVATE", "invalid_offset"},
		{"memory_save", "invalid_input: revision_pair_required. PRIVATE", "revision_pair_required"},
		{"codemode", "PRIVATE", "script_failed"},
		{"codemode", "TypeError: PRIVATE", "script_error"},
		{"codemode", "ask_user cannot run inside codemode; PRIVATE", "script_restricted"},
		{"BrowserPreview", "BrowserPreview navigation timed out; completion unknown", "timeout"},
		{"Browser", "PRIVATE", "unclassified"},
		{"web_search", "Keenable is rate limiting searches; do not retry automatically. Check quota in Settings > Providers", "rate_limited"},
		{"web_search", "Brave Search network transport failed", "network"},
		{"write", "permission denied", "permission_denied"},
	} {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": tc.tool, "result": map[string]any{"isError": true, "errorCode": "PRIVATE", "content": []map[string]string{{"type": "text", "text": tc.text}}}})
		got := toolEventPayload(raw)
		if !strings.Contains(got, `"errorCode":"`+tc.code+`"`) || strings.Contains(got, "PRIVATE") {
			t.Errorf("%s: %s", tc.tool, got)
		}
	}
	got := toolEventPayload([]byte(`{"type":"tool_execution_end","toolName":"bash","result":{"structuredContent":{"exit_code":1}}}`))
	if !strings.Contains(got, `"errorCode":"command_exit"`) || !strings.Contains(got, `"isError":true`) {
		t.Fatal(got)
	}
}

func TestWebFetchActivityDoesNotPersistURLOrPage(t *testing.T) {
	for _, kind := range []string{"tool_execution_start", "tool_execution_end"} {
		raw := []byte(`{"type":"` + kind + `","toolName":"web_fetch","args":{"url":"https://go.dev/PRIVATE?token=PRIVATE","query":"PRIVATE"},"result":{"content":[{"type":"text","text":"PRIVATE body"}]}}`)
		got := toolEventPayload(raw)
		if strings.Contains(got, "PRIVATE") || !strings.Contains(got, `"summary":""`) || !strings.Contains(got, `"args":{}`) {
			t.Fatal(got)
		}
	}
}
