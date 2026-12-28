package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToolItemsBoundedBatchDetails(t *testing.T) {
	start := toolEventPayload([]byte(`{"type":"tool_execution_start","toolName":"read_batch","args":{"files":[{"path":"a.go","ranges":[[2,10],[13,14]]},{"path":".env"},{"path":"../outside"}]}}`))
	if !strings.Contains(start, "2-10, 13-14") || strings.Contains(start, ".env") || strings.Contains(start, "outside") {
		t.Fatal(start)
	}
	result := `{"items":[{"index":0,"path":"a.go","status":"ok","ranges":[{"start":2,"end":6,"text":"SECRET_BODY"}]},{"index":1,"path":"b.go","status":"error","error_code":"SECRET_ERROR"},{"index":2,"path":"src/c.go","status":"ok","truncated":true}]}`
	raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": "read_batch", "result": map[string]any{"content": []map[string]string{{"type": "text", "text": result}}}})
	end := toolEventPayload(raw)
	var got struct {
		ToolItems                 []ToolItem
		BatchComplete, BatchItems int
		ResultIncomplete          bool
	}
	if json.Unmarshal([]byte(end), &got) != nil || strings.Contains(end, "SECRET") || got.BatchComplete != 1 || got.BatchItems != 3 || !got.ResultIncomplete || len(got.ToolItems) != 3 || got.ToolItems[0].Lines != "2-6" || got.ToolItems[1].Status != "error" || got.ToolItems[2].Status != "partial" {
		t.Fatal(end)
	}
	files := make([]map[string]string, 16)
	for i := range files {
		files[i] = map[string]string{"path": strings.Repeat("a", 450) + string(rune('a'+i)) + ".go"}
	}
	raw, _ = json.Marshal(map[string]any{"type": "tool_execution_start", "toolName": "read_batch", "args": map[string]any{"files": files}})
	if bounded := toolEventPayload(raw); len(bounded) > 8192 || !strings.Contains(bounded, "itemsClipped") {
		t.Fatal(bounded)
	}
}

func TestPatchRejectionAndPostWriteMetricsArePrivate(t *testing.T) {
	for _, code := range []string{"version_mismatch", "invalid_patch", "ambiguous_context", "context_not_found", "invalid_expected_versions", "SECRET_UNTRUSTED"} {
		raw := `{"type":"tool_execution_end","toolName":"apply_patch","isError":true,"result":{"details":{"recheckSuggested":true},"content":[{"type":"text","text":"SECRET_BODY"}],"structuredContent":{"status":"rejected","recheck_path":"SECRET_PATH","recheck_paths":["SECRET_PATH","SECRET_OTHER"],"error":"` + code + `"}}}`
		got := toolEventPayload([]byte(raw))
		if strings.Contains(got, `"recheckSuggested":true`) != (code == "version_mismatch") {
			t.Fatal(got)
		}
		if strings.Contains(got, "SECRET") || !strings.Contains(got, `"patchStatus":"rejected"`) || (code != "SECRET_UNTRUSTED" && !strings.Contains(got, `"patchErrorCode":"`+code+`"`)) {
			t.Fatal(got)
		}
	}
	for _, failed := range []string{"true", "false"} {
		raw := `{"type":"tool_execution_end","toolName":"read_batch","isError":` + failed + `,"result":{"details":{"recheckMatched":true},"content":[{"type":"text","text":"{\"items\":[{\"status\":\"ok\",\"version\":\"SECRET\"}]}"}]}}`
		got := toolEventPayload([]byte(raw))
		if strings.Contains(got, "SECRET") || strings.Contains(got, `"recheckMatched":true`) != (failed == "false") {
			t.Fatal(got)
		}
	}
	for _, tc := range []struct {
		name, mark string
		failed     bool
		want       bool
	}{
		{"read", "teammate_claim", false, true}, {"read", "teammate_scope", false, true}, {"read_batch", "batch", false, true},
		{"read", "batch", false, false}, {"read", "SECRET", false, false}, {"read_batch", "teammate_claim", false, false},
		{"grep", "teammate_claim", false, false}, {"read", "teammate_claim", true, false},
	} {
		raw := fmt.Sprintf(`{"type":"tool_execution_end","toolName":%q,"isError":%t,"result":{"details":{"readConflictV1":%q},"content":[{"type":"text","text":"x"}]}}`, tc.name, tc.failed, tc.mark)
		got := toolEventPayload([]byte(raw))
		if strings.Contains(got, "SECRET") || strings.Contains(got, "teammate_") || strings.Contains(got, `"readConflict":true`) != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, name := range []string{"edit", "write", "apply_patch"} {
		raw := `{"type":"tool_execution_end","toolName":"` + name + `","result":{"content":[{"type":"text","text":"SECRET_CHECKS"}],"details":{"impactSuggested":true}}}`
		got := toolEventPayload([]byte(raw))
		if strings.Contains(got, "SECRET") || !strings.Contains(got, `"impactSuggested":true`) {
			t.Fatal(got)
		}
	}
}

func TestToolMetricsProjection(t *testing.T) {
	for _, tc := range []struct{ name, result, want string }{
		{"bash", `{"truncated":true,"complete":true,"bytes":800,"output":"SECRET"}`, `"summaryBytesOmitted":794`},
		{"bash", `{"truncated":true,"complete":true,"redacted":true,"bytes":800,"output":"SECRET"}`, ""},
		{"read_batch", `{"items":[{"status":"ok"},{"status":"error","path":"SECRET"}]}`, `"batchComplete":1`},
		{"code_query", `{"pool_reused":false,"text":"SECRET"}`, `"poolReused":false`},
		{"code_query", `{"symbols":[{"ambiguous":true}]}`, `"resultIncomplete":true`},
		{"task_result", `{"verification_evidence":[{"id":"SECRET","reusable":true}]}`, `"reusableEvidenceShown":true`},
	} {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": tc.name, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": tc.result}}, "structuredContent": map[string]bool{"run_log": true}}})
		got := toolEventPayload(raw)
		if strings.Contains(got, "SECRET") || !strings.Contains(got, tc.want) || tc.want == "" && strings.Contains(got, "summaryBytesOmitted") {
			t.Fatalf("%s: %s", tc.name, got)
		}
	}
}

func TestToolEfficiencyActivityPrivacyAndApplyPatchReceipts(t *testing.T) {
	// Ensure new tools + code_query never leak bodies, patches, URLs or secrets into activity payloads.
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"code_query", `{"type":"tool_execution_end","toolCallId":"c1","toolName":"code_query","args":{"operation":"read_symbol","args":{"file":"secret.go"}},"result":{"content":[{"type":"text","text":"SECRET_BODY_12345"}]}}`},
		{"code_context", `{"type":"tool_execution_end","toolCallId":"c2","toolName":"code_context","args":{"query":"SECRET_QUERY","path":"pkg/a.go"},"result":{"content":[{"type":"text","text":"SECRET_BODY_12345"}]}}`},
		{"read_batch", `{"type":"tool_execution_end","toolCallId":"c3","toolName":"read_batch","args":{"files":[{"path":"a.go"}]},"result":{"content":[{"type":"text","text":"SECRET_BODY_12345"}]}}`},
		{"git_inspect", `{"type":"tool_execution_end","toolCallId":"c4","toolName":"git_inspect","args":{"include":["status"]},"result":{"content":[{"type":"text","text":"SECRET_COMMIT_MSG"}]}}`},
		{"test_impact", `{"type":"tool_execution_end","toolCallId":"c5","toolName":"test_impact","args":{"files":["a.go"]},"result":{"content":[{"type":"text","text":"SECRET_TEST_OUT"}]}}`},
		{"apply_patch", `{"type":"tool_execution_end","toolCallId":"c6","toolName":"apply_patch","args":{"patch":"SECRET_PATCH_BODY"},"result":{"content":[{"type":"text","text":"SECRET_PATCH_RES"}],"structuredContent":{"status":"partial","changed_paths":["pkg/a.go"]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := toolEventPayload([]byte(tc.raw))
			if strings.Contains(out, "SECRET_") {
				t.Fatalf("%s leaked private content into activity event: %s", tc.name, out)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(out), &decoded); err != nil {
				t.Fatalf("invalid sanitized json: %v", err)
			}
			if decoded["summary"] != "" {
				t.Fatalf("%s must have empty public summary, got %q", tc.name, decoded["summary"])
			}
			if tc.name == "apply_patch" {
				if decoded["patchStatus"] != "partial" || decoded["pathsIncomplete"] != true {
					t.Fatalf("apply_patch missing partial status metadata: %s", out)
				}
				paths, _ := decoded["changedPaths"].([]any)
				if len(paths) != 1 || paths[0] != "pkg/a.go" {
					t.Fatalf("apply_patch missing sanitized changedPaths: %s", out)
				}
			}
		})
	}

	// Verify observedChanges records apply_patch paths and marks partial apply_patch incomplete.
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "a.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	obs := newObservedChanges(root)
	obs.record("tool_execution_start", []byte(`{"toolName":"apply_patch","toolCallId":"ap1","args":{}}`))
	obs.record("tool_execution_end", []byte(`{"toolName":"apply_patch","toolCallId":"ap1","isError":true,"pathsIncomplete":true,"changedPaths":["pkg/a.go"]}`))
	if len(obs.files) != 1 || obs.files[0] != "pkg/a.go" || !obs.incomplete {
		t.Fatalf("observedChanges did not track partial apply_patch accurately: files=%v incomplete=%v", obs.files, obs.incomplete)
	}
}
