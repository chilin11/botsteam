package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestTaskResultFullReplyForLeaderAndTeamMember(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	upstream := &core.Task{ID: "task_result_architect", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_architect", Mode: core.ModeDirect, Title: "Analysis"}
	downstream := &core.Task{ID: "task_result_junior", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Title: "Apply analysis", DependencyTaskIDs: []string{upstream.ID}}
	for _, task := range []*core.Task{upstream, downstream} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	reply := strings.Repeat("完整分析🙂\n", 5000) + "J3: preserve the raw path\nJ4: body limit\nDECISION_AT_END"
	summary := store.BoundText(reply, 8192)
	if err := s.FinalizeTaskWithReply(ctx, upstream.ID, "", core.TaskCompleted, core.RunSettled, summary, "", nil, reply); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		caller    string
		replyOnly bool
	}{{parent.ID, false}, {downstream.ID, false}, {downstream.ID, true}} {
		caller := tc.caller
		name := caller
		if tc.replyOnly {
			name += "_reply_only"
		}
		t.Run(name, func(t *testing.T) {
			var all strings.Builder
			offset, pages := 0, 0
			for {
				args, _ := json.Marshal(map[string]any{"task_id": upstream.ID, "reply_offset": offset, "reply_only": tc.replyOnly})
				value, err := e.RuntimeTool(ctx, caller, "task_result", args)
				if err != nil {
					t.Fatal(err)
				}
				result := value.(map[string]any)
				text, ok := result["reply"].(string)
				if !ok || result["reply_available"] != true {
					t.Fatal("task_result exposes only the bounded summary, not the saved full reply")
				}
				if !utf8.ValidString(text) || result["reply_offset"] != offset || result["reply_source"] != "terminal_event" {
					t.Fatalf("invalid reply page metadata: %v", result["reply_source"])
				}
				if tc.replyOnly {
					raw, _ := json.Marshal(text)
					if result["result_summary"] != nil || result["handoff"] != nil || len(raw) > 6<<10 {
						t.Fatal("reply-only page repeated metadata or exceeded transport budget")
					}
				} else if result["result_summary"] != summary || result["result_summary_truncated"] != true {
					t.Fatal("summary compatibility or truncation flag lost")
				}
				all.WriteString(text)
				pages++
				if result["reply_complete"] == true {
					break
				}
				next, ok := result["next_reply_offset"].(int)
				if !ok || next <= offset || pages > 35 {
					t.Fatal("reply paging did not advance")
				}
				offset = next
			}
			if all.String() != reply || pages < 2 {
				t.Fatal("paged reply lost or duplicated text, including the decision at the end")
			}
		})
	}
}

func TestTaskResultMissingFullReplyIsNotClaimedComplete(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id     string
		status core.TaskStatus
		run    core.RunStatus
	}{{"legacy", core.TaskCompleted, core.RunSettled}, {"failed", core.TaskFailed, core.RunFailed}, {"interrupted", core.TaskCancelled, core.RunAborted}} {
		child := &core.Task{ID: tc.id, ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_architect", Mode: core.ModeDirect, Title: tc.id}
		if err := s.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
		if err := s.FinalizeTask(ctx, child.ID, "", tc.status, tc.run, "summary only", "", nil); err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(map[string]string{"task_id": child.ID})
		value, err := e.RuntimeTool(ctx, parent.ID, "task_result", args)
		if err != nil {
			t.Fatal(err)
		}
		result := value.(map[string]any)
		if result["reply_available"] != false || result["reply_complete"] != false {
			t.Fatal("legacy/failed summary presented as a complete reply")
		}
	}
}

func TestTaskResultFullReplyScopeAndOffsets(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "scoped-reply", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_architect", Mode: core.ModeDirect, Title: "Analysis"}
	otherChat, err := s.CreateConversation(ctx, parent.ProjectID, "Other chat")
	if err != nil {
		t.Fatal(err)
	}
	outsider := &core.Task{ID: "other-chat", ProjectID: parent.ProjectID, ConversationID: otherChat.ID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Title: "Other chat"}
	undeclared := &core.Task{ID: "sibling-without-dependency", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Title: "Independent work"}
	for _, task := range []*core.Task{child, outsider, undeclared} {
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	call := func(caller string, params map[string]any) (map[string]any, error) {
		args, _ := json.Marshal(params)
		value, err := e.RuntimeTool(ctx, caller, "task_result", args)
		if err != nil {
			return nil, err
		}
		return value.(map[string]any), nil
	}
	pending, err := call(parent.ID, map[string]any{"task_id": child.ID})
	if err != nil || pending["reply_available"] != false || pending["reply_unavailable_reason"] != "not_terminal" {
		t.Fatal("running work became a final delivery", err)
	}
	if err := s.FinalizeTaskWithReply(ctx, child.ID, "", core.TaskCompleted, core.RunSettled, "summary", "", nil, "private full reply🙂"); err != nil {
		t.Fatal(err)
	}
	for _, caller := range []string{parent.ID, outsider.ID, undeclared.ID} {
		if _, err := call(caller, map[string]any{"task_id": child.ID, "reply_only": true}); err == nil {
			t.Fatalf("narrow dependency reader did not deny %s", caller)
		}
	}
	result, err := call(outsider.ID, map[string]any{"task_id": child.ID})
	if err != nil {
		t.Fatal(err)
	}
	if result["reply_available"] != false || result["reply_unavailable_reason"] != "outside_conversation" {
		t.Fatal("another chat received the full reply")
	}
	for _, key := range []string{"reply", "reply_total_chars", "reply_event_id", "user_decisions", "description", "command_evidence"} {
		if _, ok := result[key]; ok {
			t.Fatal("cross-chat private result field", key)
		}
	}
	for _, params := range []map[string]any{{"reply_offset": -1}, {"reply_offset": 99999}, {"reply_limit": -1}, {"reply_limit": 8001}} {
		params["task_id"] = child.ID
		if _, err := call(parent.ID, params); err == nil {
			t.Fatal("invalid paging accepted", params)
		}
	}
	last, err := call(parent.ID, map[string]any{"task_id": child.ID, "reply_offset": 18, "reply_limit": 1})
	if err != nil || last["reply"] != "🙂" || last["reply_complete"] != true {
		t.Fatal("Unicode tail was split or lost", last, err)
	}
}

func TestTaskResultConversationFence(t *testing.T) {
	base := core.Task{ID: "caller", ProjectID: "p", Channel: "project", ConversationID: "chat", Mode: core.ModeLeader, AssignedEmployeeID: "leader"}
	for _, tc := range []struct {
		name   string
		target core.Task
		want   bool
	}{
		{"same chat", core.Task{ID: "old-member", ProjectID: "p", Channel: "project", ConversationID: "chat"}, true},
		{"other chat", core.Task{ID: "child", ParentID: "caller", ProjectID: "p", Channel: "project", ConversationID: "other"}, false},
		{"other project", core.Task{ID: "child", ParentID: "caller", ProjectID: "other", Channel: "project", ConversationID: "chat"}, false},
		{"other channel", core.Task{ID: "child", ParentID: "caller", ProjectID: "p", Channel: "direct", ConversationID: "chat"}, false},
		{"missing chat", core.Task{ID: "child", ParentID: "caller", ProjectID: "p", Channel: "project"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if sameReplyConversation(&base, &tc.target) != tc.want {
				t.Fatal("wrong full-reply scope")
			}
		})
	}
}

// A Run can stream its whole answer and still fail during teardown. The Leader
// must be able to read that text (and be told it exists) before redoing work.
func TestTaskResultExposesFailedRunStreamedText(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := context.Background()
	child := &core.Task{ID: "task_streamed_failed", ProjectID: parent.ProjectID, ParentID: parent.ID, AssignedEmployeeID: "bot_architect", Mode: core.ModeDirect, Title: "Research"}
	if err := s.CreateTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, child.ID, "run_old", "text_delta", "stale earlier attempt"); err != nil {
		t.Fatal(err)
	}
	report := strings.Repeat("调研结论🙂\n", 2000) + "FINAL_RECOMMENDATION"
	for _, chunk := range []string{report[:7], report[7:9000], report[9000:]} {
		if _, err := s.RecordEvent(ctx, child.ID, "run_new", "text_delta", chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinalizeStartupFailure(ctx, child.ID, "", "Execution failed before a final result", nil, store.PreRunUnknown); err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for offset, pages := 0, 0; ; pages++ {
		args, _ := json.Marshal(map[string]any{"task_id": child.ID, "reply_offset": offset})
		value, err := e.RuntimeTool(ctx, parent.ID, "task_result", args)
		if err != nil {
			t.Fatal(err)
		}
		result := value.(map[string]any)
		if result["reply_available"] != false || result["reply_complete"] != false || result["partial_output_available"] != true || result["partial_output_run_id"] != "run_new" {
			t.Fatalf("streamed text must be offered separately from a final reply: %v", result)
		}
		all.WriteString(result["partial_output"].(string))
		if result["partial_output_complete"] == true {
			break
		}
		next := result["next_reply_offset"].(int)
		if next <= offset || pages > 20 {
			t.Fatal("partial output paging did not advance")
		}
		offset = next
	}
	if all.String() != report {
		t.Fatal("partial output lost text or mixed in an earlier Run")
	}
	rows := []core.Task{{ID: child.ID, ParentID: parent.ID, AssignedEmployeeID: child.AssignedEmployeeID, Status: core.TaskFailed, Title: child.Title}}
	work, _, err := e.takeoverPacket(ctx, rows, &core.TaskControl{})
	if err != nil {
		t.Fatal(err)
	}
	if len(work) != 1 || work[0].PartialOutputChars != utf8.RuneCountInString(report) {
		t.Fatalf("takeover does not point at the streamed answer: %+v", work)
	}
}
