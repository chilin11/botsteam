package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"botsteam/internal/core"
)

func TestMemoryBoundaryLongGoal(t *testing.T) {
	const queryLimit = 16 * 1024
	for _, size := range []int{15084, queryLimit, 64 * 1024} {
		for _, padding := range []string{"x ", "中文 ", "🙂 "} {
			t.Run(fmt.Sprintf("%d/%s", size, padding), func(t *testing.T) {
				e, s, task := memoryFixture(t)
				ctx := context.Background()
				p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
				task.Title = "clipboard permission"
				task.Description = strings.Repeat(padding, size/len(padding)) + " goalend"
				original := task.Description
				m := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Title: "clipboard permission", Content: "clipboard permission lesson", SourceEnvironment: memoryEnvironment(p), Verification: core.VerificationValidated}
				if err := s.SaveMemory(ctx, m); err != nil {
					t.Fatal(err)
				}
				j := &job{taskID: task.ID, runID: "long-goal-run"}
				e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
				packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
				if err != nil {
					t.Fatalf("long goal must not fail startup: %v", err)
				}
				if len(packet.References) != 1 || packet.References[0].ID != m.ID {
					t.Fatal("long goal lost relevant memory")
				}
				query := specificMemoryGoal(task)
				fullQuery := task.Title + "\n" + original
				if len(query) > queryLimit || !utf8.ValidString(query) || !strings.HasPrefix(fullQuery, query) {
					t.Fatal("automatic query is not a bounded UTF-8 prefix")
				}
				if len(fullQuery) <= queryLimit && query != fullQuery {
					t.Fatal("in-budget query was shortened")
				}
				if task.Description != original || !strings.HasPrefix(packet.appendTo(fullQuery), fullQuery) {
					t.Fatal("actual task goal was truncated")
				}
			})
		}
	}
}
