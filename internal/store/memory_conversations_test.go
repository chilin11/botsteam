package store_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestMultiConversationMemoryProvenanceAndAccessTracking(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "multi_conv.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Setup project with two distinct conversations
	proj := &core.Project{ID: "proj_demo", Name: "Demo Project", RootPath: t.TempDir(), Mode: core.ModeLeader}
	if err = s.UpsertProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	emp := &core.Employee{ID: "bot_backend", Name: "Backend", Role: "backend", AutoCompact: true}
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}

	convLogin, err := s.CreateConversation(ctx, proj.ID, "Login Thread")
	if err != nil {
		t.Fatal(err)
	}
	convMig, err := s.CreateConversation(ctx, proj.ID, "Migration Thread")
	if err != nil {
		t.Fatal(err)
	}

	// Task in Conversation 1 (Login thread)
	t1 := &core.Task{ID: "task_login", ProjectID: proj.ID, AssignedEmployeeID: emp.ID, ConversationID: convLogin.ID, Title: "Setup login", Mode: core.ModeDirect, Status: core.TaskPending}
	if err = s.CreateTask(ctx, t1); err != nil {
		t.Fatal(err)
	}

	// Task in Conversation 2 (Migration thread)
	t2 := &core.Task{ID: "task_migration", ProjectID: proj.ID, AssignedEmployeeID: emp.ID, ConversationID: convMig.ID, Title: "Database migration", Mode: core.ModeDirect, Status: core.TaskPending}
	if err = s.CreateTask(ctx, t2); err != nil {
		t.Fatal(err)
	}

	// 1. Bot saves a memory while working in Conversation 1.
	memLogin := &core.MemoryEntry{
		ProjectID: proj.ID,

		SourceTaskID: t1.ID,
		Scope:        core.ScopeProject,
		Kind:         "lesson",
		Source:       "bot",
		Verification: core.VerificationRecorded,
		Title:        "JWT Secret Config",
		Content:      "Use JWT_SECRET environment variable with at least 32 characters for token signing",
	}
	if err = s.SaveMemory(ctx, memLogin); err != nil {
		t.Fatal(err)
	}
	if memLogin.ConversationID != convLogin.ID {
		t.Fatalf("expected conversation_id %q, got %q", convLogin.ID, memLogin.ConversationID)
	}

	// 2. Cross-conversation access: Task in Conversation 2 can search and recall this project-level knowledge.
	results, err := s.SearchTaskMemories(ctx, proj.ID, emp.ID, t2.ID, "JWT Secret", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) == 0 || results[0].ID != memLogin.ID {
		t.Fatalf("cross-conversation recall failed: %+v", results)
	}
	if results[0].ConversationID != convLogin.ID {
		t.Fatalf("expected recalled memory to preserve source conversation, got %q", results[0].ConversationID)
	}

	// 3. Phrase match bonus: phrase "JWT Secret Config" gets higher score than arbitrary scattered match.
	scorePhrase := store.RelevanceScore(memLogin.Title, memLogin.Content, "JWT Secret Config")
	scoreScattered := store.RelevanceScore(memLogin.Title, memLogin.Content, "Secret token")
	if scorePhrase <= scoreScattered {
		t.Fatalf("phrase match score (%d) should exceed scattered match score (%d)", scorePhrase, scoreScattered)
	}

	// 4. Utility tracking: Record access and verify access count increments.
	if err = s.RecordMemoryAccess(ctx, []string{memLogin.ID}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	updated, err := s.GetMemory(ctx, memLogin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.AccessCount != 1 || updated.LastAccessedAt == nil {
		t.Fatalf("access count not updated: access_count=%d last_accessed_at=%v", updated.AccessCount, updated.LastAccessedAt)
	}

	// 5. Ranking between two memories with identical text scores:
	// MemA has high access count (frequently used across threads).
	// MemB is newly created in Conversation 2.
	memB := &core.MemoryEntry{
		ProjectID: proj.ID,

		SourceTaskID: t2.ID,
		Scope:        core.ScopeProject,
		Kind:         "lesson",
		Source:       "bot",
		Verification: core.VerificationRecorded,
		Title:        "Another JWT Note",
		Content:      "Use JWT_SECRET token signing in handlers",
	}
	if err = s.SaveMemory(ctx, memB); err != nil {
		t.Fatal(err)
	}
	// Record multiple accesses for memLogin to show utility preference.
	for i := 0; i < 3; i++ {
		_ = s.RecordMemoryAccess(ctx, []string{memLogin.ID}, time.Now().UTC())
	}
	loginLatest, _ := s.GetMemory(ctx, memLogin.ID)
	if loginLatest.AccessCount != 4 {
		t.Fatalf("expected access count 4, got %d", loginLatest.AccessCount)
	}

	// Searching from a 3rd task without conversation affinity ranks higher utility first when scores are tied
	convOther, err := s.CreateConversation(ctx, proj.ID, "Other Thread")
	if err != nil {
		t.Fatal(err)
	}
	t3 := &core.Task{ID: "task_other", ProjectID: proj.ID, AssignedEmployeeID: emp.ID, ConversationID: convOther.ID, Title: "Other thread", Mode: core.ModeDirect, Status: core.TaskPending}
	if err = s.CreateTask(ctx, t3); err != nil {
		t.Fatal(err)
	}
	rankedList, err := s.SearchTaskMemories(ctx, proj.ID, emp.ID, t3.ID, "JWT_SECRET", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rankedList) < 2 || rankedList[0].ID != memLogin.ID {
		t.Fatalf("expected high-utility memory to rank first, got: %+v", rankedList)
	}

	// 6. Test restart and backfill of conversation_id for older memories.
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reloaded, err := reopened.GetMemory(ctx, memLogin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ConversationID != convLogin.ID || reloaded.AccessCount != 4 {
		t.Fatalf("state lost on restart: conversation=%s access=%d", reloaded.ConversationID, reloaded.AccessCount)
	}
}

func TestMemoryKnowledgeBudgetIncludesConversationProvenance(t *testing.T) {
	m := core.MemoryEntry{
		ID:         "mem_1",
		Scope:      core.ScopeProject,
		ProjectID:  "proj_botsteam",
		EmployeeID: "bot_frontend",

		ConversationID: "conv_main",
		Verification:   core.VerificationRecorded,
		Revision:       1,
		Title:          "Frontend Router",
		Content:        "Router configured in app.js",
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"conversation_id":"conv_main"`) {
		t.Fatalf("serialized memory JSON missing conversation_id: %s", raw)
	}
}
