package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func employeeReadFixture(t *testing.T) (*Store, *core.Task, string) {
	t.Helper()
	s, _ := memoryStore(t)
	task := memoryTask(t, s, "read-pins", "proj_botsteam", "bot_architect")
	p := relinkTestProject("private-source", t.TempDir())
	if err := s.UpsertProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	return s, task, p.ID
}
func employeeReadPin(t *testing.T, s *Store, task *core.Task, project, label string, tier core.MemoryPinTier) *core.MemoryEntry {
	t.Helper()
	return putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: project, Title: label + " title", Content: label + " sentence. Body never sent.", Evidence: "evidence never sent", Summary: label + " conclusion", PinTier: tier, Verification: core.VerificationValidated})
}
func TestEmployeeCoreTaskPolicyProjection(t *testing.T) {
	s, task, foreign := employeeReadFixture(t)
	ctx := t.Context()
	generic := employeeReadPin(t, s, task, "", "generic", core.MemoryPinTitle)
	own := employeeReadPin(t, s, task, task.ProjectID, "own", core.MemoryPinSummary)
	cross := employeeReadPin(t, s, task, foreign, "outside", core.MemoryPinSummary)
	label := employeeReadPin(t, s, task, foreign, "label", core.MemoryPinTitle)
	employeeReadPin(t, s, task, task.ProjectID, "not pinned", core.MemoryPinNone)
	employeeReadPin(t, s, &core.Task{AssignedEmployeeID: "bot_reviewer"}, task.ProjectID, "peer", core.MemoryPinSummary)
	for _, pair := range [][2]string{{foreign, task.AssignedEmployeeID}, {task.ProjectID, "bot_reviewer"}} {
		if _, err := s.EmployeeCoreForTask(ctx, pair[0], pair[1], task.ID); !errors.Is(err, ErrMemoryNotFound) {
			t.Fatal(err)
		}
	}
	get := func() EmployeeCoreSnapshot {
		t.Helper()
		v, err := s.EmployeeCoreForTask(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	snap := get()
	if len(snap.Items) != 4 || !snap.Policy.Defaulted || snap.Items[0].ID != own.ID || snap.Items[1].ID != cross.ID || snap.Items[2].ID != generic.ID || snap.Items[3].ID != label.ID {
		t.Fatal(snap)
	}
	if snap.Items[0].EffectiveSummary != own.Summary || snap.Items[0].FreshnessInput.Content != own.Content || snap.Items[2].CrossProject || snap.Items[2].EffectiveSummary != "" {
		t.Fatal(snap)
	}
	raw, _ := json.Marshal(snap.Items)
	if strings.Contains(string(raw), "outside") || strings.Contains(string(raw), "label") || strings.Contains(string(raw), "never sent") || !snap.Items[1].CrossProject || snap.Items[1].Representation != MemoryRefOnly {
		t.Fatal(string(raw))
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	snap = get()
	a, b := snap.Items[1], snap.Items[3]
	if snap.Policy.Revision != 1 || a.Title != "" || a.EffectiveSummary != cross.Summary || a.FreshnessInput.Content != "" || b.Title != label.Title || b.EffectiveSummary != "" || b.FreshnessInput.ProjectID != "" {
		t.Fatal(snap)
	}
	if _, err := s.db.Exec(`UPDATE memories SET project_id='deleted',summary='' WHERE id=?`, cross.ID); err != nil {
		t.Fatal(err)
	}
	if row := get().Items[1]; !row.CrossProject || row.EffectiveSummary != "outside sentence." || row.Title != "" {
		t.Fatal(row)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemoryOff, 1); err != nil {
		t.Fatal(err)
	}
	snap = get()
	if len(snap.Items) != 2 || snap.Items[0].ID != own.ID || snap.Items[1].ID != generic.ID {
		t.Fatal(snap)
	}
	if _, err := s.db.Exec(`UPDATE memories SET summary=? WHERE id=?`, "sk-"+strings.Repeat("a", 38), own.ID); err != nil {
		t.Fatal(err)
	}
	if v := get(); len(v.Items) != 1 || v.Items[0].ID != generic.ID {
		t.Fatal(v)
	}
	if _, err := s.db.Exec(`PRAGMA ignore_check_constraints=ON;UPDATE project_memory_policy SET cross_project='bad';PRAGMA ignore_check_constraints=OFF`); err != nil {
		t.Fatal(err)
	}
	if result, err := s.EmployeeCoreForTask(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID); !errors.Is(err, ErrInvalidMemoryPolicy) || len(result.Items) > 0 {
		t.Fatal(result, err)
	}
}

func TestEmployeeCoreResolveHistoricalDisclosure(t *testing.T) {
	s, task, foreign := employeeReadFixture(t)
	ctx := t.Context()
	a := employeeReadPin(t, s, task, foreign, "outside", core.MemoryPinSummary)
	b := employeeReadPin(t, s, task, foreign, "label", core.MemoryPinTitle)
	c := employeeReadPin(t, s, task, foreign, "opaque", core.MemoryPinTitle)
	refs := []MemoryRef{{a.ID, 1}, {b.ID, 1}, {c.ID, 1}}
	if _, err := s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"employee_core":[{"id":%q,"revision":1,"representation":"ref_only"}]}`, c.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"employee_core":[{"id":%q,"revision":1,"representation":"summary"},{"id":%q,"revision":1,"representation":"title"}]}`, a.ID, b.ID)); err != nil {
		t.Fatal(err)
	}
	updated := "different"
	for _, m := range []*core.MemoryEntry{a, c} {
		if _, err := s.UpdateMemoryMetadata(ctx, m.ID, MemoryMetadata{ProjectID: foreign, ExpectedRevision: 1, Summary: &updated}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ResolveMemories(ctx, task.ProjectID, task.ID, refs)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].State != "changed" || list[0].Title != "" || list[0].EffectiveSummary != a.Summary || list[0].Summary == nil || *list[0].Summary != a.Summary || list[0].PinTier == nil || *list[0].PinTier != a.PinTier || list[1].Title != b.Title || list[1].Summary != nil || list[1].EffectiveSummary != "" {
		t.Fatal(list)
	}
	raw, _ := json.Marshal(list[2])
	if string(raw) != fmt.Sprintf(`{"id":%q,"revision":1,"state":"restricted"}`, c.ID) {
		t.Fatal(string(raw))
	}
	f := MemoryFeedback{ProjectID: task.ProjectID, TaskID: task.ID, Revision: 1, RequestID: "restricted-v1", Type: "helpful"}
	if _, err := s.FeedbackMemory(ctx, c.ID, f); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	if _, err := s.RecordEvent(ctx, task.ID, "run", "memory_boundary", fmt.Sprintf(`{"employee_core":[{"id":%q,"revision":2,"representation":"ref_only"}]}`, c.ID)); err != nil {
		t.Fatal(err)
	}
	f.Revision = 7
	if _, err := s.FeedbackMemory(ctx, c.ID, f); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemoryOff, 1); err != nil {
		t.Fatal(err)
	}
	list, err = s.ResolveMemories(ctx, task.ProjectID, task.ID, refs)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list {
		raw, _ = json.Marshal(item)
		if string(raw) != fmt.Sprintf(`{"id":%q,"revision":1,"state":"unavailable"}`, item.ID) {
			t.Fatal(string(raw))
		}
	}
}

func TestEmployeeCoreOverflowHistoricalDisclosure(t *testing.T) {
	ctx := t.Context()
	s, task, foreign := employeeReadFixture(t)
	opaque := employeeReadPin(t, s, task, foreign, "opaque", core.MemoryPinSummary)
	empty := employeeReadPin(t, s, task, foreign, "empty", core.MemoryPinTitle)
	title := employeeReadPin(t, s, task, foreign, "label", core.MemoryPinTitle)
	summary := employeeReadPin(t, s, task, foreign, "text", core.MemoryPinSummary)
	record := func(payload string) {
		t.Helper()
		if _, err := s.RecordEvent(ctx, task.ID, "run", "memory_boundary", payload); err != nil {
			t.Fatal(err)
		}
	}
	// ref_only redacts the tier. Both omitted and explicitly empty stay opaque.
	record(fmt.Sprintf(`{"round":1,"employee_overflow":[{"id":%q,"revision":1,"reason":"byte_budget"},{"id":%q,"revision":1,"pin_tier":"","reason":"slot_limit"}]}`, opaque.ID, empty.ID))
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*core.MemoryEntry{opaque, empty} {
		rows, err := s.ResolveMemories(ctx, task.ProjectID, task.ID, []MemoryRef{{m.ID, 1}})
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		raw, _ := json.Marshal(rows[0])
		if string(raw) != fmt.Sprintf(`{"id":%q,"revision":1,"state":"restricted"}`, m.ID) {
			t.Fatal(string(raw))
		}
		for _, rev := range []int{1, 99} {
			f := MemoryFeedback{ProjectID: task.ProjectID, TaskID: task.ID, Revision: rev, RequestID: "opaque-" + m.ID, Type: "helpful"}
			if _, err := s.FeedbackMemory(ctx, m.ID, f); !errors.Is(err, ErrMemoryNotFound) {
				t.Fatal(rev, err)
			}
		}
	}
	// On an opted-in task, a retry in round 2 must preserve both ceilings.
	reader := memoryTask(t, s, "retry-pins", task.ProjectID, task.AssignedEmployeeID)
	check := func() {
		t.Helper()
		rows, err := s.ResolveMemories(ctx, reader.ProjectID, reader.ID, []MemoryRef{{title.ID, 1}, {summary.ID, 1}})
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		for _, r := range rows {
			if r.State != "current" || r.Kind != "" || r.AuthorEmployeeID != "" || r.UpdatedAt != nil {
				t.Fatal(r)
			}
		}
		if rows[0].Title != title.Title || rows[0].Summary != nil || rows[0].EffectiveSummary != "" || rows[0].SummarySource != "" || rows[1].Title != "" || rows[1].Summary == nil || *rows[1].Summary != summary.Summary || rows[1].EffectiveSummary != summary.Summary {
			t.Fatal(rows)
		}
	}
	for _, payload := range []string{
		`{"round":1,"employee_overflow":[{"id":%q,"revision":1,"pin_tier":"title","reason":"slot_limit"},{"id":%q,"revision":1,"pin_tier":"summary","reason":"byte_budget"}]}`,
		`{"round":2,"employee_core":[{"id":%q,"revision":1,"pin_tier":"title","representation":"title"},{"id":%q,"revision":1,"pin_tier":"summary","representation":"summary"}]}`,
	} {
		if _, err := s.RecordEvent(ctx, reader.ID, "retry-run", "memory_boundary", fmt.Sprintf(payload, title.ID, summary.ID)); err != nil {
			t.Fatal(err)
		}
		check()
	}
	for _, m := range []*core.MemoryEntry{title, summary} {
		f := MemoryFeedback{ProjectID: reader.ProjectID, TaskID: reader.ID, Revision: 1, RequestID: "visible-" + m.ID, Type: "helpful"}
		if got, err := s.FeedbackMemory(ctx, m.ID, f); err != nil || !got.Applied {
			t.Fatal(got, err)
		}
	}
}
