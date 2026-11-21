package store

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMemorySearchQueryLimits(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "query-limit-task", "proj_botsteam", "bot_backend_senior")
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, ProjectID: task.ProjectID, Title: "clipboard permission", Content: "clipboard permission lesson", Verification: core.VerificationValidated})
	private := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: "bot_frontend", ProjectID: task.ProjectID, Title: "clipboard permission", Content: "clipboard private lesson", Verification: core.VerificationValidated})
	const limit = 16 * 1024
	for _, size := range []int{4097, 15084, limit, limit + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			query := "clipboard permission " + strings.Repeat("x", size-len("clipboard permission "))
			found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, query, 5)
			if size > limit {
				if err == nil {
					t.Fatal("unbounded direct query accepted")
				}
				return
			}
			if err != nil || !hasMemory(found, m.ID) || hasMemory(found, private.ID) {
				t.Fatalf("bounded query failed recall or privacy: %v", err)
			}
		})
	}
	// Even a byte-bounded query can exceed SQLite's expression-depth limit.
	var query strings.Builder
	query.WriteString("clipboard permission ")
	for i := 0; i < 1200; i++ {
		fmt.Fprintf(&query, "term%d ", i)
	}
	found, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, query.String(), 5)
	if err != nil || !hasMemory(found, m.ID) || hasMemory(found, private.ID) {
		t.Fatalf("many-token query failed recall or privacy: %v", err)
	}
}
