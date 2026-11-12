package store

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"botsteam/internal/core"
)

func TestMemoryAliasesPersistWithoutChangingIdentityOrTrust(t *testing.T) {
	s, path := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "alias-source", "proj_botsteam", "bot_backend_senior")
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Source: "bot", SourceTaskID: task.ID, Title: "Clipboard write", Content: "Use clipboard-sanitized-write in Electron main frame", Aliases: []string{"  复制按钮失败  ", "Clipboard", "CLIPBOARD"}, Retrieval: &core.MemoryMatch{Method: "fake"}})
	want := []string{"复制按钮失败", "Clipboard"}
	if !reflect.DeepEqual(m.Aliases, want) || m.Retrieval != nil {
		t.Fatalf("normalization: %+v", m)
	}
	rev, err := s.GetMemoryRevision(ctx, m.ID, 1)
	if err != nil || !reflect.DeepEqual(rev.Aliases, want) || rev.Retrieval != nil {
		t.Fatalf("snapshot: %+v %v", rev, err)
	}
	duplicate := *m
	duplicate.ID = ""
	duplicate.Revision = 0
	duplicate.Aliases = []string{"different search hint"}
	if err = s.SaveMemory(ctx, &duplicate); err != nil || duplicate.ID != m.ID || duplicate.Verification != core.VerificationRecorded || !reflect.DeepEqual(duplicate.Aliases, want) {
		t.Fatalf("duplicate rewrote provenance/aliases: %+v %v", duplicate, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetMemory(ctx, m.ID)
	if err != nil || !reflect.DeepEqual(got.Aliases, want) || got.ContentKey != ContentKey(m.Content) || got.SourceTaskID != task.ID {
		t.Fatalf("restart lost data: %+v %v", got, err)
	}
	list, err := reopened.ListMemories(ctx, MemoryFilter{ProjectID: task.ProjectID, Query: "复制按钮"})
	if err != nil || len(list) != 1 || list[0].ID != m.ID {
		t.Fatalf("management aliases: %+v %v", list, err)
	}
	// Search normalization is not identity normalization.
	for _, pair := range [][2]string{{"API_KEY", "api_key"}, {"C", "C++"}, {"C++", "C#"}, {"-10", "10"}, {"1.5", "15"}} {
		if ContentKey(pair[0]) == ContentKey(pair[1]) {
			t.Fatalf("identities merged: %v", pair)
		}
	}
}

func TestMemoryAliasesRejectUnsafeOrUnboundedInput(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	for _, aliases := range [][]string{{"sk-abcdefghijklmnopqrstuvwxy"}, {"bad\x00alias"}, {"bad\nline"}, {string([]byte{0xff})}, {strings.Repeat("界", 49)}, {strings.Repeat("界", 48), strings.Repeat("文", 48), strings.Repeat("字", 48), strings.Repeat("中", 48)}, {"1", "2", "3", "4", "5", "6", "7", "8", "9"}} {
		m := core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Title: "safe", Content: "safe content", Aliases: aliases}
		if err := s.SaveMemory(ctx, &m); err == nil {
			t.Fatalf("unsafe aliases accepted: %q", aliases)
		}
		if m.ID != "" || m.Revision != 0 {
			t.Fatal("failed validation mutated caller")
		}
	}
}

func TestNewMemoryReplacementRequiresObservedRevisionAndOnlyOneWins(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "cas-source", "proj_botsteam", "bot_backend_senior")
	base := core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Source: "bot", SourceTaskID: task.ID, Title: "port", Content: "old port 8000"}
	old := putMemory(t, s, base)
	for _, revision := range []int{0, old.Revision + 1} {
		correction := base
		correction.Content = "correct port 9000"
		correction.ReplacesID = old.ID
		correction.ExpectedRevision = revision
		if err := s.SaveMemory(ctx, &correction); !errors.Is(err, ErrMemoryConflict) {
			t.Fatalf("expected revision %d: %v", revision, err)
		}
		latest, _ := s.GetMemory(ctx, old.ID)
		if latest.Revision != 1 || latest.Verification != core.VerificationRecorded || correction.ID != "" {
			t.Fatal("conflict archived or inserted data")
		}
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, content := range []string{"port 9001", "port 9002"} {
		wg.Add(1)
		go func(content string) {
			defer wg.Done()
			correction := base
			correction.Content = content
			correction.ReplacesID = old.ID
			correction.ExpectedRevision = old.Revision
			results <- s.SaveMemory(ctx, &correction)
		}(content)
	}
	wg.Wait()
	close(results)
	wins, conflicts := 0, 0
	for err := range results {
		if err == nil {
			wins++
		} else if errors.Is(err, ErrMemoryConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("wins=%d conflicts=%d", wins, conflicts)
	}
	latest, _ := s.GetMemory(ctx, old.ID)
	if latest.Revision != 2 || latest.Verification != core.VerificationStale {
		t.Fatalf("archive: %+v", latest)
	}
	// A user edit between read and replacement must not be lost either.
	user := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "user", Content: "user version one", Source: "user", Verification: core.VerificationValidated})
	observed := user.Revision
	user.Content = "user version two"
	if err := s.SaveMemory(ctx, user); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(user)
	next := core.MemoryEntry{Scope: user.Scope, ProjectID: user.ProjectID, Title: "correction", Content: "stale user correction", Source: "user", Verification: core.VerificationValidated, ReplacesID: user.ID, ExpectedRevision: observed}
	if err := s.SaveMemory(ctx, &next); !errors.Is(err, ErrMemoryConflict) {
		t.Fatalf("stale user correction: %v", err)
	}
	latest, _ = s.GetMemory(ctx, user.ID)
	after, _ := json.Marshal(latest)
	if string(before) != string(after) || next.ID != "" {
		t.Fatal("stale correction changed target")
	}
}

func TestMemoryRecallGatesRelevanceBeforeKindAndExplainsAliasMatches(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "relevance-source", "proj_botsteam", "bot_backend_senior")
	for _, name := range []string{"network", "database", "payments", "routing", "storage"} {
		putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Kind: "rule", Title: name + " convention", Content: "The mandatory " + name + " rule", Verification: core.VerificationValidated})
	}
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Source: "bot", SourceTaskID: task.ID, Title: "Electron clipboard permission", Content: "Clipboard writes require a trusted main frame permission handler", Aliases: []string{"复制按钮失败"}})
	search := func(query string) []core.MemoryEntry {
		t.Helper()
		list, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, query, 5)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	for _, query := range []string{"clipboard", "复制按钮总是失败"} {
		list := search(query)
		if len(list) != 1 || list[0].ID != m.ID || list[0].Retrieval == nil || list[0].Retrieval.Method != "keyword" {
			t.Fatalf("query %q: %+v", query, list)
		}
		if query != "clipboard" && !reflect.DeepEqual(list[0].Retrieval.Fields, []string{"aliases"}) {
			t.Fatalf("invented alias explanation: %+v", list[0].Retrieval)
		}
	}
	for _, query := range []string{"the please with", "请问如何一下", "database clipboard unrelated query"} {
		if list := search(query); len(list) != 0 {
			t.Fatalf("noise/weak query %q recalled %+v", query, list)
		}
	}
	noAlias := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Clipboard only English", Content: "Clipboard reference without translation", Verification: core.VerificationValidated})
	if hasMemory(search("复制按钮总是失败"), noAlias.ID) {
		t.Fatal("lexical search invented cross-language semantics")
	}
	stored, _ := s.GetMemory(ctx, m.ID)
	snapshot, _ := s.GetMemoryRevision(ctx, m.ID, 1)
	if stored.Retrieval != nil || snapshot.Retrieval != nil {
		t.Fatal("query metadata persisted as a fact")
	}
	// Alias changes and candidate prefilter change together; old snapshots stay intact.
	stored.Source, stored.Verification, stored.Aliases = "user", core.VerificationValidated, []string{"拷贝故障"}
	if err := s.SaveMemory(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if hasMemory(search("复制按钮总是失败"), m.ID) || !hasMemory(search("拷贝故障"), m.ID) {
		t.Fatal("alias revision left a stale prefilter")
	}
	snapshot, _ = s.GetMemoryRevision(ctx, m.ID, 1)
	if !reflect.DeepEqual(snapshot.Aliases, m.Aliases) {
		t.Fatal("alias update changed old snapshot")
	}
}

func TestMemoryDeliveryCountDoesNotChangeRanking(t *testing.T) {
	s, _ := memoryStore(t)
	ctx := context.Background()
	task := memoryTask(t, s, "ranking-source", "proj_botsteam", "bot_backend_senior")
	old := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Clipboard reference", Content: "clipboard alpha", Verification: core.VerificationValidated})
	newer := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Clipboard reference", Content: "clipboard beta", Verification: core.VerificationValidated})
	if _, err := s.db.Exec(`UPDATE memories SET updated_at=? WHERE id=?`, old.UpdatedAt.Add(-1), old.ID); err != nil {
		t.Fatal(err)
	}
	before, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "clipboard", 5)
	if err != nil || len(before) != 2 || before[0].ID != newer.ID {
		t.Fatalf("initial ordering: %+v %v", before, err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET access_count=100000 WHERE id=?`, old.ID); err != nil {
		t.Fatal(err)
	}
	after, err := s.SearchTaskMemories(ctx, task.ProjectID, task.AssignedEmployeeID, task.ID, "clipboard", 5)
	if err != nil || len(after) != len(before) {
		t.Fatal(err)
	}
	for i := range before {
		if before[i].ID != after[i].ID {
			t.Fatal("delivery count changed relevance ranking")
		}
	}
}

func TestMemoryKeywordEvidencePreservesTechnicalNames(t *testing.T) {
	for _, tc := range []struct {
		title, query string
		match        bool
	}{
		{"engineering", "gin", false}, {"SQLite数据库迁移", "SQLite迁移", true},
		{"C++", "C++", true}, {"C#", "C++", false}, {"C++", "C#", false},
		{"Go build", "Go build", true}, {"the title", "the please", false},
	} {
		evidence, score := ExplainMemoryMatch(core.MemoryEntry{Title: tc.title}, tc.query)
		if (score > 0) != tc.match || (evidence != nil) != tc.match {
			t.Fatalf("%q / %q: %+v %d", tc.title, tc.query, evidence, score)
		}
	}
}

func TestMemoryLongTaskClauseMatchingAndNegatives(t *testing.T) {
	query := "Please fix Electron clipboard write permission and preserve indentation then check macOS packaging tests and document responsive layout behavior"
	for _, tc := range []struct {
		title, content string
		match          bool
	}{
		{"Electron clipboard", "clipboard-sanitized-write permission in trusted main frame", true},
		{"Unrelated rule", "the and with should please", false},
		{"layout", "generic unrelated text", false},
		{"SQLite数据库迁移", "preserve revision snapshots", false},
	} {
		m := core.MemoryEntry{Title: tc.title, Content: tc.content}
		got, _ := ExplainMemoryMatch(m, query)
		if (got != nil) != tc.match {
			t.Fatalf("%s: %+v", tc.title, got)
		}
	}
}

func TestMemorySourceEnvironmentSnapshotsAndValidation(t *testing.T) {
	s, path := memoryStore(t)
	ctx := context.Background()
	m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Title: "environment", Content: "source environment retained", SourceEnvironment: "local:darwin:opaque", Verification: core.VerificationValidated})
	rev, err := s.GetMemoryRevision(ctx, m.ID, 1)
	if err != nil || rev.SourceEnvironment != m.SourceEnvironment {
		t.Fatalf("environment snapshot: %+v %v", rev, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetMemory(ctx, m.ID)
	if err != nil || got.SourceEnvironment != m.SourceEnvironment {
		t.Fatal("environment lost on reopen")
	}
	for _, env := range []string{strings.Repeat("x", 161), "bad\nline", string([]byte{0xff})} {
		bad := core.MemoryEntry{Scope: core.ScopeProject, ProjectID: "proj_botsteam", Title: "bad", Content: "bad env", SourceEnvironment: env}
		if err = reopened.SaveMemory(ctx, &bad); err == nil {
			t.Fatalf("bad env accepted: %q", env)
		}
	}
}

func TestEmployeeMemoryRemainsManageableAfterSourceDeletion(t *testing.T) {
	for _, removeProject := range []bool{false, true} {
		t.Run(map[bool]string{false: "task", true: "project"}[removeProject], func(t *testing.T) {
			s, _ := memoryStore(t)
			ctx := context.Background()
			conv, err := s.CreateConversation(ctx, "proj_botsteam", "source")
			if err != nil {
				t.Fatal(err)
			}
			task := memoryTask(t, s, "deleted-source", "proj_botsteam", "bot_backend_senior")
			if _, err = s.db.ExecContext(ctx, `UPDATE tasks SET conversation_id=?,status='completed' WHERE id=?`, conv.ID, task.ID); err != nil {
				t.Fatal(err)
			}
			m := putMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, ProjectID: task.ProjectID, EmployeeID: task.AssignedEmployeeID, Source: "bot", SourceTaskID: task.ID, Title: "retained experience", Content: "retained old lesson"})
			convID := conv.ID
			if removeProject {
				convID = ""
			}
			if err = s.DeleteHistory(ctx, task.ProjectID, convID); err != nil {
				t.Fatal(err)
			}
			list, err := s.ListMemories(ctx, MemoryFilter{Scope: core.ScopeEmployee, EmployeeID: task.AssignedEmployeeID, AllEmployeeProjects: true, Query: "retained"})
			if err != nil || len(list) != 1 {
				t.Fatalf("retained management: %+v %v", list, err)
			}
			correction := &core.MemoryEntry{Scope: m.Scope, ProjectID: m.ProjectID, EmployeeID: m.EmployeeID, Source: "user", Title: m.Title, Content: "corrected retained lesson", Verification: core.VerificationValidated, ReplacesID: m.ID, ExpectedRevision: m.Revision}
			if err = s.SaveMemory(ctx, correction); err != nil {
				t.Fatalf("correct deleted source: %v", err)
			}
			if _, err = s.ReviewMemory(ctx, correction.ID, m.ProjectID, correction.Revision, core.VerificationStale, ""); err != nil {
				t.Fatalf("archive deleted source: %v", err)
			}
			if _, err = s.ReviewMemory(ctx, m.ID, m.ProjectID, 2, core.VerificationStale, ""); err != nil {
				t.Fatalf("manage original source: %v", err)
			}
			spoof := *m
			spoof.ID = ""
			spoof.Content = "new spoofed source"
			spoof.ReplacesID = ""
			spoof.ExpectedRevision = 0
			if err = s.SaveMemory(ctx, &spoof); err == nil {
				t.Fatal("fresh spoofed missing source accepted")
			}
		})
	}
}
