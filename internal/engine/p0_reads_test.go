package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestPinInvalidationThresholdAndOrder(t *testing.T) {
	e, _, task := memoryFixture(t)
	for _, n := range []int{0, 1, 24, 25, 127, 128} {
		cp := memoryCheckpoint{Initialized: true, Pins: map[string]int{}}
		for i := n - 1; i >= 0; i-- {
			cp.Pins[fmt.Sprintf("m%03d", i)] = i + 1
		}
		j := &job{memory: &memoryState{checkpoint: cp}}
		packet, err := e.prepareMemoryBoundary(context.Background(), j, task, nil, false)
		want := n
		if n > 24 {
			want = 0
		}
		if err != nil || packet.Recheck != (n > 24) || len(packet.Invalidated) != want || len(packet.next.Pins) != 0 {
			t.Fatalf("pins=%d %+v %v", n, packet, err)
		}
		for i, ref := range packet.Invalidated {
			if ref.ID != fmt.Sprintf("m%03d", i) || ref.Revision != i+1 {
				t.Fatal(ref)
			}
		}
	}
}
func TestFreshnessCacheBoundary(t *testing.T) {
	p := &core.Project{ID: "p", RootPath: t.TempDir()}
	m := core.MemoryEntry{ProjectID: p.ID, Content: "src/a.go src/b.go src/c.go src/d.go"}
	missing := map[string]bool{}
	f := checkMemoryFreshness(m, p.ID, p.RootPath, time.Now(), missing)
	if f == nil || len(f.MissingPaths) != 3 || len(missing) != 3 {
		t.Fatal(f, missing)
	}
	m.Content = "src/a.go"
	check := newMemoryFreshnessCheck(p, p.ID)
	if check(m) == nil {
		t.Fatal("missing not flagged")
	}
	if err := os.Mkdir(filepath.Join(p.RootPath, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.RootPath, "src", "a.go")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	m.Content = "src/./a.go"
	if check(m) == nil || newMemoryFreshnessCheck(p, p.ID)(m) != nil {
		t.Fatal("normalized cache leaked across boundaries or not reused")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if newMemoryFreshnessCheck(p, p.ID)(m) == nil {
		t.Fatal("missed deletion")
	}
	p.Workspace = &core.WorkspaceRef{Kind: core.WorkspaceSSH}
	if newMemoryFreshnessCheck(p, p.ID)(m) != nil {
		t.Fatal("probed SSH path locally")
	}
}
func TestPackLazyProjectNames(t *testing.T) {
	var mems []core.MemoryEntry
	for i := range 10 {
		mems = append(mems, core.MemoryEntry{ID: fmt.Sprint(i), ProjectID: fmt.Sprint(i), Verification: core.VerificationValidated})
	}
	mems[0].Verification = core.VerificationStale
	var calls []string
	rows, _ := packMemories(mems, 1<<16, &core.Task{ProjectID: "1"}, memoryPacking{projectName: func(id string) string { calls = append(calls, id); return "name-" + id }})
	if len(rows) != 5 || rows[0].LearnedIn != "" || rows[4].LearnedIn != "name-5" || strings.Join(calls, ",") != "2,3,4,5" {
		t.Fatalf("%v %v", rows, calls)
	}
}
func TestTeamProjectionAndSiblingLimit(t *testing.T) {
	e, s, parent := memoryFixture(t)
	ctx := context.Background()
	routes := delegationRoutes{}
	roster, gate, err := e.routedTeamAndGate(ctx, routes)
	if err != nil {
		t.Fatal(err)
	}
	want, err := e.routedTeamMembers(ctx, routes)
	if err != nil || !reflect.DeepEqual(roster, want) || gate != e.reviewGateID(ctx, routes) {
		t.Fatal("different roster or gate", err)
	}
	for i := range 17 {
		child := &core.Task{ID: fmt.Sprintf("child-%02d", i), ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: parent.AssignedEmployeeID, Title: "child", Mode: core.ModeDirect, ReadOnly: i%2 == 0}
		if err := s.CreateTask(ctx, child); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.UpdateTaskStatus(ctx, "child-03", core.TaskCompleted); err != nil {
		t.Fatal(err)
	}
	task, err := s.GetTask(ctx, "child-00")
	if err != nil {
		t.Fatal(err)
	}
	task.DependencyTaskIDs = []string{"child-01", "child-02"}
	scopes, err := e.siblingScopes(ctx, task, nil)
	if err != nil || len(scopes) != 12 {
		t.Fatal(scopes, err)
	}
	for i, row := range scopes {
		if row.TaskID != fmt.Sprintf("child-%02d", i+4) || row.ReadOnly != (i%2 == 0) {
			t.Fatal(row)
		}
	}
}
func TestToolEndHeaderProjection(t *testing.T) {
	for _, name := range []string{"read", "memory_search"} {
		raw := []byte(`{"type":"tool_execution_end","toolName":"` + name + `","toolCallId":"call","result":{"content":[{"type":"text","text":"` + strings.Repeat("private", 20000) + `"},{"type":"image","data":"private"}]}}`)
		h := readToolEventHeader(raw)
		if h.invalid || h.ToolName != name || h.ToolCallID != "call" {
			t.Fatal(h)
		}
		want := `{"args":{},"isError":false,`
		if name == "read" {
			want += `"summary":"",`
		}
		want += `"toolCallId":"call","toolName":"` + name + `","type":"tool_execution_end"}`
		if got := toolEventPayload(raw); got != want {
			t.Fatalf("unexpected projection %.150s", got)
		}
	}
	bad := []byte(`{"toolName":"read",`)
	if !readToolEventHeader(bad).invalid || toolEventPayload(bad) != `{"type":"invalid_tool_event"}` {
		t.Fatal("invalid input")
	}
}
