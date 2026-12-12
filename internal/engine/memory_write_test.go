package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestBotMemoryCommittedEventsOnly(t *testing.T) {
	e, s, task := memoryFixture(t)
	runs := []string{"first-save", "second-forget"}
	for _, id := range runs {
		if err := s.CreateRun(t.Context(), &core.Run{ID: id, TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, Status: core.RunRunning}); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan core.Event, 8)
	e.SubscribeEvents(events)
	defer e.UnsubscribeEvents(events)
	call := func(tool, args, code string) map[string]any {
		t.Helper()
		run := runs[0]
		if tool == "memory_forget" {
			run = runs[1]
		}
		v, err := e.RuntimeTool(WithRuntimeRun(t.Context(), run), task.ID, tool, json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		out := v.(map[string]any)
		if out["code"] != code || out["ok"] != (code != "duplicate_archived") {
			t.Fatal(out)
		}
		return out
	}
	const args = `{"title":"PRIVATE_TITLE","content":"PRIVATE_BODY"}`
	result := call("memory_save", args, "created")
	call("memory_save", args, "unchanged")
	call("memory_forget", fmt.Sprintf(`{"id":%q,"revision":1}`, result["id"]), "replaced")
	call("memory_save", args, "duplicate_archived")
	persisted, err := s.ListEvents(t.Context(), task.ID, 0, 100)
	if err != nil || len(persisted) != 2 || len(events) != 2 {
		t.Fatal(persisted, len(events), err)
	}
	for i, kind := range []string{"memory_recorded", "memory_forgotten"} {
		ev := <-events
		if ev.RunID != runs[i] || persisted[i].RunID != runs[i] || ev.ID != persisted[i].ID || ev.Type != kind || strings.Contains(ev.Payload, "PRIVATE") {
			t.Fatal(ev)
		}
	}
}
