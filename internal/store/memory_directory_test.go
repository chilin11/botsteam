package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMemoryDirectoryScopeAndRedaction(t *testing.T) {
	ctx := t.Context()
	s, task, foreign := employeeReadFixture(t)
	foreignRow := employeeReadPin(t, s, task, foreign, "private", core.MemoryPinTitle)
	local := employeeReadPin(t, s, task, task.ProjectID, "local", core.MemoryPinNone)
	stale := employeeReadPin(t, s, task, "", "stale", core.MemoryPinNone)
	if _, err := s.ReviewMemory(ctx, stale.ID, "", 1, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	unsafe := employeeReadPin(t, s, task, task.ProjectID, "unsafe", core.MemoryPinTitle)
	if _, err := s.db.Exec(`UPDATE memories SET evidence=? WHERE id=?`, "sk-"+strings.Repeat("b", 38), unsafe.ID); err != nil {
		t.Fatal(err)
	}
	for _, v := range []core.VerificationStatus{core.VerificationCandidate, core.VerificationRejected} {
		putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, Verification: v})
	}
	employeeReadPin(t, s, &core.Task{AssignedEmployeeID: "bot_reviewer"}, task.ProjectID, "hidden", core.MemoryPinTitle)
	opts := MemoryDirectoryOptions{Scope: core.ScopeEmployee}
	list := func() MemoryDirectoryPage {
		t.Helper()
		p, err := s.ListTaskMemoryDirectory(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, opts)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	page := list()
	if len(page.Items) != 2 || page.Items[0].ID != foreignRow.ID || page.Items[1].ID != local.ID {
		t.Fatal(page)
	}
	raw, _ := json.Marshal(page.Items[0])
	if string(raw) != fmt.Sprintf(`{"id":%q,"revision":1,"representation":"ref_only"}`, foreignRow.ID) {
		t.Fatal(string(raw))
	}
	raw, _ = json.Marshal(page)
	for _, key := range []string{"private", "conclusion", "content", "summary", "aliases", "source", "evidence", "project_id", "employee_id", "hidden", "unsafe"} {
		if strings.Contains(string(raw), key) {
			t.Fatal(key, string(raw))
		}
	}
	opts.IncludeArchived = true
	page = list()
	if len(page.Items) != 3 || page.Items[2].ID != stale.ID {
		t.Fatal(page)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemorySummary, 0); err != nil {
		t.Fatal(err)
	}
	if page = list(); page.Items[0].Title != foreignRow.Title {
		t.Fatal(page)
	}
	if _, err := s.SetProjectMemoryPolicy(ctx, task.ProjectID, MemoryOff, 1); err != nil {
		t.Fatal(err)
	}
	if page = list(); len(page.Items) != 2 || page.Items[0].ID != local.ID {
		t.Fatal(page)
	}
	if _, err := s.ListTaskMemoryDirectory(ctx, task.ProjectID, "bot_reviewer", task.ID, opts); !errors.Is(err, ErrMemoryNotFound) {
		t.Fatal(err)
	}
	for _, bad := range []MemoryDirectoryOptions{{Scope: "private"}, {Limit: 21}, {Limit: -1}, {Offset: -1}} {
		if _, err := s.ListTaskMemoryDirectory(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, bad); !errors.Is(err, ErrMemoryInput) {
			t.Fatal(err)
		}
	}
	if current, err := s.GetMemory(ctx, local.ID); err != nil || current.AccessCount != 0 {
		t.Fatal(current, err)
	}
}
func TestMemoryDirectoryBudgetAndProgress(t *testing.T) {
	ctx := t.Context()
	s, task, _ := employeeReadFixture(t)
	for i := range 24 {
		title := strings.Repeat("长", 145)
		if i == 8 {
			title = strings.Repeat("<", 512)
		}
		putMemory(t, s, core.MemoryEntry{Scope: core.ScopeTask, ProjectID: task.ProjectID, TaskID: task.ID, Title: title, Verification: core.VerificationValidated})
	}
	opts := MemoryDirectoryOptions{Scope: core.ScopeTask, Limit: 4}
	seen := map[string]bool{}
	for {
		p, err := s.ListTaskMemoryDirectory(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, opts)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(p)
		if err != nil || len(b) > 2048 || len(p.Items) > 4 || p.NextOffset != opts.Offset+len(p.Items) || p.HasMore && len(p.Items) == 0 {
			t.Fatal(err, len(b), p)
		}
		for _, row := range p.Items {
			if seen[row.ID] {
				t.Fatal("duplicate", row.ID)
			}
			seen[row.ID] = true
		}
		if !p.HasMore {
			break
		}
		opts.Offset = p.NextOffset
	}
	if len(seen) != 24 {
		t.Fatal(len(seen))
	}
}
