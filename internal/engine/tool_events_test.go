package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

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
