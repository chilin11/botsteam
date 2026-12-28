package api

import (
	"encoding/json"
	"testing"
)

func TestToolArgumentsNewToolsValidation(t *testing.T) {
	validCases := []struct {
		name string
		raw  string
	}{
		{"read_batch", `{"files":[{"path":"a.go","ranges":[[1,10],[20,30]]},{"path":"b.go"}],"force":true}`},
		{"apply_patch", `{"patch":"*** Begin Patch\n*** End Patch","expected_versions":[{"path":"a.go","version":"abc"}]}`},
		{"test_impact", `{"files":["a.go"],"symbols":["Foo"],"scope":"direct"}`},
		{"code_context", `{"query":"serveWebFetch","path":"internal/api","include":["definitions","references"],"budget_tokens":4000}`},
		{"git_inspect", `{"include":["branch","status"],"limit":5}`},
		{"web_fetch", `{"urls":["https://go.dev/doc/"],"prompt":"summarize","max_chars":2000}`},
		{"web_fetch", `{"url":"https://go.dev/doc/"}`},
	}
	for _, tc := range validCases {
		if _, f := normalizeToolArguments(tc.name, json.RawMessage(tc.raw)); f != nil {
			t.Errorf("%s valid input failed: %+v", tc.name, f)
		}
	}

	invalidCases := []struct {
		name     string
		raw      string
		wantCode string
	}{
		{"read_batch", `{"files":[]}`, "invalid_type"},
		{"read_batch", `{"files":[{"path":"a.go","ranges":[[10,5]]}]}`, "invalid_type"},
		{"read_batch", `{"files":[{"path":"a.go","extra":1}]}`, "invalid_type"},
		{"apply_patch", `{"patch":"x","expected_versions":[]}`, "invalid_type"},
		{"apply_patch", `{"patch":"x","expected_versions":[{"path":"a.go"}]}`, "invalid_type"},
		{"test_impact", `{"files":[]}`, "invalid_type"},
		{"code_context", `{"query":"x","include":[]}`, "invalid_type"},
		{"git_inspect", `{"include":[]}`, "invalid_type"},
		{"web_fetch", `{"url":"https://go.dev/","urls":["https://go.dev/"]}`, "exclusive_fields"},
		{"web_fetch", `{"max_chars":1000}`, "exclusive_fields"},
		{"web_fetch", `{"urls":[]}`, "invalid_type"},
		{"read_batch", `{"files":[{"path":"a.go"}],"files":[{"path":"b.go"}]}`, "duplicate_key"},
	}
	for _, tc := range invalidCases {
		if _, f := normalizeToolArguments(tc.name, json.RawMessage(tc.raw)); f == nil || f.Code != tc.wantCode {
			t.Errorf("%s (%s): got %+v, want %s", tc.name, tc.raw, f, tc.wantCode)
		}
	}

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"read_batch", `{"files":[{"path":"btlog://run/1"}]}`},
		{"code_context", `{"query":"x","path":"btlog://run/1"}`},
		{"apply_patch", `{"patch":"btlog://run/1"}`},
		{"test_impact", `{"files":["btlog://run/1"]}`},
	} {
		if !reservedLogPath(tc.name, json.RawMessage(tc.raw)) {
			t.Errorf("reservedLogPath missed %s: %s", tc.name, tc.raw)
		}
	}
}
