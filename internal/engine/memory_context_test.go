package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func TestMemoryBoundaryDeliveryInvalidationAndPrivacy(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	p := &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}
	task.Title = "Electron clipboard write permission"
	j := &job{taskID: task.ID, runID: "memory-run"}
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	for i := 0; i < 5; i++ {
		m := &core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Title: "Electron clipboard", Content: fmt.Sprintf("clipboard write permission lesson %d", i), SourceEnvironment: memoryEnvironment(p), Verification: core.VerificationValidated}
		if err := s.SaveMemory(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// Unknown environments are manually discoverable but not automatically sent.
	unknown := &core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Electron clipboard", Content: "unknown environment", Verification: core.VerificationValidated}
	if err := s.SaveMemory(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	// Two full references, then two summary cards (exposure, not delivery).
	packet, err := e.prepareMemoryBoundary(ctx, j, task, p, true)
	if err != nil || len(packet.References) != 4 || len(packet.inputReferences()) != 2 || packet.References[2].Representation != memoryCardRepresentation || !packet.References[3].ReadRequired {
		t.Fatalf("startup: %+v %v", packet, err)
	}
	if len(packet.appendTo("")) > memoryStartupBudget {
		t.Fatal("full boundary budget exceeded")
	}
	cp, _ := e.memorySnapshot(j)
	if cp.Initialized || len(cp.Pins) != 0 {
		t.Fatal("lookup advanced delivery cursor")
	}
	for _, row := range packet.References {
		if row.ID == unknown.ID {
			t.Fatal("unknown environment auto-delivered")
		}
	}
	cp = e.acceptMemoryBoundary(j, packet)
	if !cp.Initialized || len(cp.Pins) != 4 {
		t.Fatalf("accepted cursor: %+v", cp)
	}
	stable, err := e.prepareMemoryBoundary(ctx, j, task, p, false)
	if err != nil || stable.appendTo("base") != "base" {
		t.Fatal("unchanged references mechanically reinjected")
	}
	old := packet.References[0]
	if _, err = s.ReviewMemory(ctx, old.ID, task.ProjectID, old.Revision, core.VerificationStale, ""); err != nil {
		t.Fatal(err)
	}
	changed, err := e.prepareMemoryBoundary(ctx, j, task, p, false)
	if err != nil || len(changed.Invalidated) != 1 || changed.Invalidated[0].ID != old.ID || len(changed.References) != 0 {
		t.Fatalf("invalidation: %+v %v", changed, err)
	}
	// Re-authorize carried history as the successor Bot; never return old bodies.
	successor := *task
	successor.ID = "successor-memory-task"
	successor.AssignedEmployeeID = "bot_frontend"
	if err = s.CreateTask(ctx, &successor); err != nil {
		t.Fatal(err)
	}
	hidden, err := e.prepareMemoryBoundary(ctx, j, &successor, p, false)
	b, _ := json.Marshal(hidden)
	if err != nil || len(hidden.Invalidated) != 4 || strings.Contains(string(b), "lesson") || len(hidden.References) != 0 {
		t.Fatalf("private body crossed Bot: %s %v", b, err)
	}
	e.markMemoryRefresh(task.ID, j.runID)
	refresh, err := e.prepareMemoryBoundary(ctx, j, task, p, false)
	if err != nil || !refresh.Recheck {
		t.Fatal("compaction did not require refresh")
	}
	// A later compaction receipt must not be erased by an earlier prompt ACK.
	e.markMemoryRefresh(task.ID, j.runID)
	cp = e.acceptMemoryBoundary(j, refresh)
	if !cp.Refresh {
		t.Fatal("late compaction receipt was lost")
	}
}

func TestMemoryReceiptAndCheckpointBounds(t *testing.T) {
	e, _, task := memoryFixture(t)
	j := &job{taskID: task.ID, runID: "receipt-run"}
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	receipt := func(failed bool) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"toolName": "memory_search", "isError": failed, "result": map[string]any{"content": []any{map[string]any{"type": "text", "text": "[{\"id\":\"memory-id\",\"revision\":3}]"}}}})
		return b
	}
	e.observeMemoryReceipt(task.ID, j.runID, "tool_execution_end", receipt(true))
	cp, _ := e.memorySnapshot(j)
	if len(cp.Pins) != 0 {
		t.Fatal("failed tool result advanced cursor")
	}
	e.observeMemoryReceipt(task.ID, j.runID, "tool_execution_end", receipt(false))
	cp, _ = e.memorySnapshot(j)
	if cp.Pins["memory-id"] != 3 {
		t.Fatal("successful Pi receipt missing")
	}
	clone := cloneMemoryCheckpoint(cp)
	clone.Pins["memory-id"] = 99
	if cp.Pins["memory-id"] != 3 {
		t.Fatal("checkpoint map aliases")
	}
	for i := 0; i < 200; i++ {
		addMemoryPin(&cp, fmt.Sprintf("ref-%03d", i), 1)
	}
	if len(cp.Pins) != memoryCheckpointLimit || !cp.Overflow {
		t.Fatal("unbounded cursor")
	}
	j.memory.checkpoint = cp
	packet, err := e.prepareMemoryBoundary(context.Background(), j, task, nil, false)
	if err != nil || !packet.Recheck || len(packet.appendTo("")) > memoryStartupBudget {
		t.Fatalf("overflow: %v %d", err, len(packet.appendTo("")))
	}
}

func TestMemoryEnvironmentIsAuthoritativeAndOpaque(t *testing.T) {
	e, s, task := memoryFixture(t)
	ctx := context.Background()
	result, err := e.proposeMemory(ctx, task, json.RawMessage(`{"title":"environment lesson","content":"check current environment"}`))
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.GetMemory(ctx, result.(map[string]any)["id"].(string))
	p, _ := s.GetProject(ctx, task.ProjectID)
	if err != nil || m.SourceEnvironment != memoryEnvironment(p) {
		t.Fatalf("environment not Go-derived: %+v %v", m, err)
	}
	if _, err = e.proposeMemory(ctx, task, json.RawMessage(`{"title":"spoof","content":"x","source_environment":"local:fake"}`)); err == nil {
		t.Fatal("model chose environment")
	}
	local := memoryEnvironment(&core.Project{RootPath: t.TempDir()})
	if !strings.HasPrefix(local, "local:") || strings.Contains(local, "/Users/") {
		t.Fatalf("path disclosure: %s", local)
	}
	remote := &core.Project{Workspace: &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "private-host", CanonicalRoot: "/secret/project", RootIdentity: "inode", OS: "linux", Arch: "arm64"}}
	env := memoryEnvironment(remote)
	if !strings.HasPrefix(env, "ssh:linux:") || strings.Contains(env, "secret") || strings.Contains(env, "private-host") {
		t.Fatalf("remote disclosure: %s", env)
	}
	remote.Workspace.RootIdentity = ""
	if memoryEnvironment(remote) != "" {
		t.Fatal("unverified remote got environment identity")
	}
}

func TestMemoryToolEventsDoNotCopyPrivateArgumentsOrResults(t *testing.T) {
	for _, name := range []string{"memory_search", "memory_save", "memory_forget"} {
		for _, kind := range []string{"tool_execution_start", "tool_execution_end"} {
			raw, _ := json.Marshal(map[string]any{"type": kind, "toolName": name, "toolCallId": "call", "args": map[string]string{"title": "PRIVATE_TITLE", "query": "PRIVATE_QUERY"}, "result": map[string]any{"content": []any{map[string]string{"type": "text", "text": "PRIVATE_BODY"}}}})
			payload := toolEventPayload(raw)
			if strings.Contains(payload, "PRIVATE_") || !strings.Contains(payload, name) {
				t.Fatalf("private tool projection: %s", payload)
			}
		}
	}
	for _, text := range []string{"继续", "好！", "Continue", "ok"} {
		if specificMemoryGoal(&core.Task{Title: text, Description: text}) != "" {
			t.Fatalf("generic goal searched: %s", text)
		}
	}
}

func TestMemorySearchFailureEventsOnlyExposeFixedReasons(t *testing.T) {
	for message, want := range map[string]string{
		errMemoryArgs.Error(): "invalid_arguments", errMemoryQuery.Error(): "invalid_arguments", errMemoryRef.Error(): "invalid_arguments",
		"Error: " + errMemoryCursor.Error(): "invalid_cursor", errMemoryChanged.Error(): "revision_changed",
		"memory not found": "unavailable", errMemoryPageSize.Error(): "page_budget", errMemoryRef.Error() + " PRIVATE_REF": "unclassified",
	} {
		b, _ := json.Marshal(map[string]any{"type": "tool_execution_end", "toolName": "memory_search", "toolCallId": "c", "args": map[string]string{"query": "PRIVATE_QUERY", "cursor": "PRIVATE_CURSOR"}, "result": map[string]any{"isError": true, "content": []any{map[string]string{"type": "text", "text": message}}}})
		out := toolEventPayload(b)
		var event map[string]any
		if json.Unmarshal([]byte(out), &event) != nil || event["memoryErrorCode"] != want || strings.Contains(out, "PRIVATE") || strings.Contains(out, message) {
			t.Fatalf("unexpected public diagnostic: %s", out)
		}
	}
}

func TestMemoryPromptPreparationCrashAndLostAcknowledgement(t *testing.T) {
	e, _, task := memoryFixture(t)
	ctx := context.Background()
	j := &job{taskID: task.ID, runID: "recovery-run"}
	e.jobs[task.ID] = j
	defer delete(e.jobs, task.ID)
	old := memoryCheckpoint{Initialized: true, Pins: map[string]int{"previous-reference": 1}}
	plan := sessionPlan{dir: filepath.Join(t.TempDir(), "private-history"), id: "session-memory", kind: sessionNewTurn, marker: sessionMarker{TaskID: task.ID, Memory: &old}}
	e.beginMemoryContext(j, plan)
	packet := memoryBoundary{Note: memoryBoundaryNote, next: memoryCheckpoint{Initialized: true, Pins: map[string]int{"new-reference": 2}}, References: []recalledMemory{{ID: "new-reference", Revision: 2}}}
	e.stageMemoryPrompt(ctx, j, plan, plan.marker, packet)
	raw, err := os.ReadFile(filepath.Join(plan.dir, markerFile))
	if err != nil {
		t.Fatal(err)
	}
	var pending sessionMarker
	if err = json.Unmarshal(raw, &pending); err != nil {
		t.Fatal(err)
	}
	if !pending.Memory.Refresh || !pending.Memory.Overflow || pending.Memory.Pins["new-reference"] != 0 {
		t.Fatalf("preparation falsely confirmed body: %+v", pending)
	}
	cp, _ := e.memorySnapshot(j)
	if cp.Pins["new-reference"] != 0 {
		t.Fatal("prepared prompt moved in-memory cursor")
	}
	e.persistMemoryAttempt(ctx, j, plan, &pending, false)
	raw, _ = os.ReadFile(filepath.Join(plan.dir, markerFile))
	_ = json.Unmarshal(raw, &pending)
	if !pending.Memory.Refresh || pending.Memory.Pins["new-reference"] != 0 {
		t.Fatal("lost ACK confirmed pending packet")
	}
	cp = e.acceptMemoryBoundary(j, packet)
	confirmed := plan.marker
	confirmed.Memory = &cp
	e.persistMemoryAttempt(ctx, j, plan, &confirmed, true) // accepted, later cancelled
	raw, _ = os.ReadFile(filepath.Join(plan.dir, markerFile))
	_ = json.Unmarshal(raw, &confirmed)
	if confirmed.Memory.Pins["new-reference"] != 2 {
		t.Fatal("accepted then cancelled lost exposure")
	}
	blocked := filepath.Join(t.TempDir(), "not-a-directory")
	if err = os.WriteFile(blocked, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	plan.dir = blocked
	fallback := e.stageMemoryPrompt(ctx, j, plan, plan.marker, packet)
	if len(fallback.References) != 0 || !fallback.Recheck || len(fallback.next.Pins) != 0 {
		t.Fatal("marker failure still offered optional body")
	}
	// The receipt carries its actual Run identity, never a task-only checkpoint.
	e.observeMemoryReceipt(task.ID, "old-run", "tool_execution_end", json.RawMessage(`{"toolName":"memory_search","result":{"content":[{"type":"text","text":"[{\"id\":\"late-ref\",\"revision\":1}]"}]}}`))
	cp, _ = e.memorySnapshot(j)
	if cp.Pins["late-ref"] != 0 {
		t.Fatal("old Run receipt polluted successor")
	}
}
