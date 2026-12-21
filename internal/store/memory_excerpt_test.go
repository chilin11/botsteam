package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"botsteam/internal/core"
)

func TestMemorySummaryValidation(t *testing.T) {
	for _, letter := range []string{"e", "字", "🙂"} {
		exact := strings.Repeat(letter, 120)
		m := core.MemoryEntry{Summary: "  " + exact + "  "}
		if err := validateSummary(&m); err != nil || m.Summary != exact {
			t.Fatal(m, err)
		}
		m.Summary += letter
		var input *MemoryInputError
		if err := validateSummary(&m); !errors.As(err, &input) || input.Reason != "summary_too_long" {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"\xff", "line\n", "\tx", "one. Two", "第一句。第二句", "x！next", "x；y", "a\u2028b", "x\x00"} {
		if err := validateSummary(&core.MemoryEntry{Summary: bad}); !errors.Is(err, ErrMemoryInput) {
			t.Errorf("accepted %q", bad)
		}
	}
	m := core.MemoryEntry{Summary: "检查 main.go v1.2.3？！", Content: "different"}
	if text, source := EffectiveMemorySummary(m); text != m.Summary || source != "authored" {
		t.Fatal(text, source)
	}
	for body, want := range map[string]string{" \r\n main.go v1.2.3. Second.": "main.go v1.2.3.", "第一句！？后续": "第一句！？", "一行\n换行": "一行", "first; next": "first;", strings.Repeat("🙂", 121): strings.Repeat("🙂", 119) + "…"} {
		text, source := EffectiveMemorySummary(core.MemoryEntry{Content: body})
		if text != want || source != "content_excerpt" {
			t.Error(text, source)
		}
	}
	m.Summary = "sk-" + strings.Repeat("a", 38)
	var input *MemoryInputError
	if err := validateMemory(&m); !errors.As(err, &input) || input.Reason != "possible_credential" || strings.Contains(err.Error(), m.Summary) {
		t.Fatal(err)
	}
	if text, source := EffectiveMemorySummary(m); text != "" || source != "" || runtimeMemoryTextSafe(&m) {
		t.Fatal("unsafe excerpt")
	}
}

func TestMemorySummaryDrift(t *testing.T) {
	ctx := context.Background()
	s, _ := memoryStore(t)
	title, summary, empty := "fact", "authoredneedle", ""
	in := ManagedMemoryInput{Scope: core.ScopeProject, MemoryMetadata: MemoryMetadata{Title: &title, ProjectID: "proj_botsteam", Summary: &summary}, Content: "Case Matters"}
	r, err := s.SaveManagedMemory(ctx, in)
	if err != nil || r.Summary != summary {
		t.Fatal(r, err)
	}
	if hits, err := s.SearchMemories(ctx, r.Scope, r.ProjectID, summary, 5); err != nil || hasMemory(hits, r.ID) {
		t.Fatal(hits, err)
	}
	in.ReplacesID, in.ExpectedRevision, in.Content = r.ID, 1, "Case   Matters"
	if same, err := s.SaveManagedMemory(ctx, in); err != nil || same.Code != "unchanged" || same.Revision != 1 {
		t.Fatal(same, err)
	}
	in.Content = "case matters"
	for _, v := range []*string{&summary, nil} {
		in.Summary = v
		var input *MemoryInputError
		if _, err = s.SaveManagedMemory(ctx, in); !errors.As(err, &input) || input.Reason != "summary_sync_required" {
			t.Fatal(err)
		}
	}
	in.SummaryConfirmed = true
	next, err := s.SaveManagedMemory(ctx, in)
	if err != nil || next.ID == r.ID || next.Summary != summary {
		t.Fatal(next, err)
	}
	in.ReplacesID, in.Content, in.SummaryConfirmed, in.Summary = next.ID, "clear body", false, &empty
	cleared, err := s.SaveManagedMemory(ctx, in)
	if err != nil || cleared.Summary != "" {
		t.Fatal(cleared, err)
	}
	updated, err := s.UpdateMemoryMetadata(ctx, cleared.ID, MemoryMetadata{ProjectID: in.ProjectID, ExpectedRevision: 1, Summary: &summary})
	if err != nil || updated.Revision != 2 || updated.Summary != summary {
		t.Fatal(updated, err)
	}
	in.ReplacesID, in.ExpectedRevision, in.Content = updated.ID, 2, "third body"
	changed := "new conclusion"
	in.Summary = &changed
	if r, err = s.SaveManagedMemory(ctx, in); err != nil || r.Summary != changed {
		t.Fatal(r, err)
	}
}

func TestMemorySnippetProjection(t *testing.T) {
	m := core.MemoryEntry{Retrieval: &core.MemoryMatch{Method: "keyword", Fields: []string{"content"}}, Summary: "short"}
	for _, tc := range []struct{ body, q, want string }{
		{"Earlier. main.go v1.2.3 works. Later.", "main.go", "main.go v1.2.3 works."},
		{"前文。数据库迁移成功；后文", "数据库迁移", "数据库迁移成功；"},
		{"Intro. We persisted rows. Other.", "persisting", "We persisted rows."},
		{"First alpha. Then beta. Last.", "beta alpha", "First alpha."},
		{"First alpha. Now beta alpha. Last.", "beta alpha", "Now beta alpha."},
		{"No hits.", "notpresent", ""}, {"short", "short", ""},
	} {
		m.Content = tc.body
		if got := MemorySnippet(m, tc.q); got != tc.want {
			t.Errorf("%q: %q want %q", tc.q, got, tc.want)
		}
	}
	m.Content = strings.Repeat("🙂", 130) + "迁移" + strings.Repeat("中", 130)
	if got := MemorySnippet(m, "迁移"); !utf8.ValidString(got) || utf8.RuneCountInString(got) > 160 || !strings.Contains(got, "迁移") || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatal(got)
	}
	m.Retrieval.Method = "semantic"
	if MemorySnippet(m, "迁移") != "" {
		t.Fatal("invented semantic hit")
	}
	m.Retrieval.Method = "keyword"
	m.Retrieval.Fields = []string{"aliases"}
	if MemorySnippet(m, "迁移") != "" {
		t.Fatal("invented body hit")
	}
}
