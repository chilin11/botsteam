package sshmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCoordinatorPiCatalogCurrent(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("checking generated Pi catalog requires node")
	}
	if out, err := exec.Command("node", "generate_coordinator.mjs", "--check").CombinedOutput(); err != nil {
		t.Fatalf("catalog drift: %v: %s", err, out)
	}
}

func TestCoordinatorCatalogAndPrivateRelay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix socket")
	}
	var calls atomic.Int32
	socket, close, err := CoordinatorHost(t.Context(), func(ctx context.Context, name string, args json.RawMessage) (any, error) {
		calls.Add(1)
		return map[string]any{"name": name}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(close)
	for path, perm := range map[string]os.FileMode{socket: 0600, filepath.Dir(socket): 0700} {
		if s, e := os.Lstat(path); e != nil || s.Mode().Perm() != perm {
			t.Fatalf("not private: %s", path)
		}
	}
	list := exchange(t, socket, msg(1, "tools/list", "{}"))[0]
	var result struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct{ Type string }
			}
		}
	}
	if err := json.Unmarshal(list, &result); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range result.Result.Tools {
		if tool.InputSchema.Type != "object" {
			t.Fatal(tool.Name)
		}
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if want := strings.Fields("delegate_task delegate_tasks memory_forget memory_list memory_save memory_search skill_list skill_read skill_save task_history task_result team_list workflow_list workflow_run"); !slices.Equal(names, want) {
		t.Fatal(names)
	}
	good := `{"assigned_employee_id":"worker","title":"read","description":"describe it","assessment":{"work_class":"standard","selection_reason":"user chose worker"}}`
	goodRO := `{"assigned_employee_id":"worker","title":"audit","description":"inspect ACP","read_only":true,"assessment":{"work_class":"routine","selection_reason":"read-only shard"}}`
	goodPlanRO := `{"plan_id":"p-ro","summary":"audit","tasks":[{"key":"acp","assigned_employee_id":"worker","title":"ACP","description":"inspect","acceptance":"report","read_only":true,"assessment":{"work_class":"routine","selection_reason":"shard"}}]}`
	doc, err := os.ReadFile("../../docs/DELEGATION.md")
	if err != nil {
		t.Fatal(err)
	}
	_, guide, ok := strings.Cut(string(doc), "### ACP 协调派工速查")
	if !ok {
		t.Fatal("missing ACP dispatch guide")
	}
	_, block, ok := strings.Cut(guide, "```json\n")
	guidePlan, _, closed := strings.Cut(block, "\n```")
	var compact bytes.Buffer // stdio MCP expects one JSON-RPC message per line.
	if !ok || !closed || json.Compact(&compact, []byte(guidePlan)) != nil {
		t.Fatal("missing or invalid guide plan JSON")
	}
	for _, tc := range []struct {
		name, args string
		okay       bool
	}{
		{"memory_list", `{"scope":"employee","include_archived":true,"limit":20,"offset":0}`, true},
		{"memory_save", `{"title":"a","content":"b","summary":"text","summary_confirmed":true,"pin_tier":"summary"}`, true},
		{"memory_search", `{"query":"test","allow_deferred":true}`, false},
		{"team_list", "{}", true}, {"delegate_task", good, true}, {"delegate_task", goodRO, true}, {"delegate_tasks", goodPlanRO, true}, {"task_result", `{"task_id":"child","reply_limit":8000}`, true},
		{"delegate_tasks", compact.String(), true},
		{"ssh_command", `{"command":"no"}`, false}, {"ask_user", "{}", false}, {"loop_create", "{}", false},
		{"team_list", `{"task_id":"other"}`, false}, {"delegate_task", strings.Replace(good, `"title":`, `"handoff":{"source_employee_id":"spoof"},"title":`, 1), false},
		{"delegate_task", strings.Replace(goodRO, `"read_only":true`, `"read_only":"yes"`, 1), false},
		{"task_result", `{"task_id":"a","task_id":"b"}`, false}, {"task_result", `{"task_ID":"x"}`, false},
		{"task_result", `{"task_id":"x","reply_limit":8001}`, false}, {"delegate_task", strings.Replace(good, "standard", "unknown", 1), false},
		{"delegate_task", strings.Replace(good, `"work_class":`, `"run_id":"spoof","work_class":`, 1), false},
	} {
		before := calls.Load()
		resp := exchange(t, socket, toolFrame(1, tc.name, tc.args))[0]
		payload(t, resp, !tc.okay)
		if (calls.Load() > before) != tc.okay {
			t.Fatalf("unexpected dispatch %s %s", tc.name, tc.args)
		}
	}
	close()
	if _, e := os.Lstat(socket); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("socket survived teardown", e)
	}
}

func TestCoordinatorDiagnosticsNeverEchoHostText(t *testing.T) {
	for _, tc := range []struct{ name, msg, want string }{{"delegate_task", `target member "PRIVATE" not found`, "team_list"}, {"delegate_tasks", "task delegation budget exceeded (32 children)", "budget"}, {"delegate_tasks", "task acp: read_only task cannot require shell", "read_only"}, {"workflow_run", `workflow "PRIVATE" not found`, "workflow_list"}, {"team_list", "read /PRIVATE: database unavailable", "failed"}} {
		got := coordinatorProblem(tc.name, errors.New(tc.msg))
		if !strings.Contains(got, tc.want) || strings.Contains(got, "PRIVATE") {
			t.Fatal(got)
		}
	}
}

func TestMemberCatalogServesKnowledgeToolsOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix socket")
	}
	var calls atomic.Int32
	socket, close, err := MemberHost(t.Context(), func(ctx context.Context, name string, args json.RawMessage) (any, error) {
		calls.Add(1)
		if name == "memory_save" {
			return nil, errors.New("inactive or unauthorized BotsTeam tool call /PRIVATE")
		}
		return map[string]any{"name": name}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(close)
	var result struct {
		Result struct{ Tools []struct{ Name string } }
	}
	if err := json.Unmarshal(exchange(t, socket, msg(1, "tools/list", "{}"))[0], &result); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range result.Result.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, MemberToolNames()) || len(names) != 9 {
		t.Fatal(names)
	}
	for _, tc := range []struct {
		name, args string
		okay       bool
	}{
		{"memory_list", `{}`, true}, {"memory_list", `{"limit":0}`, false}, {"memory_list", `{"limit":21}`, false},
		{"memory_list", `{"offset":-1}`, false}, {"memory_list", `{"scope":"all"}`, false}, {"memory_list", `{"task_id":"other"}`, false},
		{"memory_list", `{"employee_id":"other"}`, false}, {"memory_list", `{"project_id":"other"}`, false}, {"memory_list", `{"all_projects":true}`, false},
		{"memory_save", `{"title":"a","content":"b","confirm":true}`, false},
		{"memory_search", `{"query":"deploy target"}`, true}, {"skill_list", `{"query":"notes"}`, true}, {"task_history", `{"query":"release"}`, true},
		{"task_result", `{"task_id":"child","reply_only":true,"reply_offset":0}`, true},
		{"team_list", "{}", false}, {"delegate_task", "{}", false}, {"workflow_run", "{}", false}, {"ask_user", "{}", false},
	} {
		before := calls.Load()
		payload(t, exchange(t, socket, toolFrame(1, tc.name, tc.args))[0], !tc.okay)
		if (calls.Load() > before) != tc.okay {
			t.Fatalf("unexpected dispatch %s %s", tc.name, tc.args)
		}
	}
	resp := exchange(t, socket, toolFrame(1, "memory_save", `{"title":"t","content":"x","scope":"project","kind":"fact"}`))[0]
	if strings.Contains(string(resp), "PRIVATE") || strings.Contains(string(resp), "coordinator") {
		t.Fatalf("member diagnostic leaked or misnamed: %s", resp)
	}
}

func TestTaskResultCoordinatorAndMemberProblem(t *testing.T) {
	for _, tc := range []struct{ msg, hint string }{
		{"invalid reply_offset or reply_limit (maximum 8000 characters)", "8000"},
		{"reply_offset exceeds reply length", "next_reply_offset"},
		{"only a declared and completed upstream delivery can be read here", "completed upstream sibling"},
		{"reply_only requires the same conversation", "same conversation"},
		{"cannot inspect task from another project", "Access denied"},
		{"task_id required", "task_id"},
		{"invalid question_after_event_id", "question_after_event_id"},
		{"task PRIVATE not found", "No visible record"},
	} {
		err := errors.New("/PRIVATE: " + tc.msg)
		for _, got := range []string{coordinatorProblem(DeliveryTool, err), memberProblem(err)} {
			if !strings.Contains(got, tc.hint) || strings.Contains(got, "PRIVATE") {
				t.Fatal(tc.msg, got)
			}
		}
	}
	for _, member := range []bool{false, true} {
		for _, args := range []string{`{"task_id":"PRIVATE","reply_limit":12000}`, `{"task_id":"PRIVATE","reply_offset":-1}`, `{"task_id":"PRIVATE","dependency_only":false}`, `{"task_id":""}`} {
			raw := (coordinatorCatalog{member: member}).invoke(t.Context(), json.RawMessage(`1`), DeliveryTool, json.RawMessage(args), nil)
			if !bytes.Contains(raw, []byte("8000")) || !bytes.Contains(raw, []byte("next_reply_offset")) || bytes.Contains(raw, []byte("PRIVATE")) {
				t.Fatal(string(raw))
			}
		}
	}
}
