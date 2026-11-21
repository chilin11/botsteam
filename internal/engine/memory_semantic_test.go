package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func addSemanticMemory(t *testing.T, s *store.Store, m core.MemoryEntry) core.MemoryEntry {
	t.Helper()
	if m.Verification == "" {
		m.Verification = core.VerificationValidated
	}
	if err := s.SaveMemory(context.Background(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func searchFixtureMemory(t *testing.T, e *Engine, task *core.Task, query string) []recalledMemory {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"query": query, "allow_deferred": true})
	r, err := e.RuntimeTool(context.Background(), task.ID, "memory_search", args)
	if err != nil {
		t.Fatal(err)
	}
	return r.([]recalledMemory)
}

func TestMemorySemanticPreservesExactAndScopedCandidates(t *testing.T) {
	e, s, task := memoryFixture(t)
	gradle := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Gradle wrapper", Content: "Run :app:assembleDebug with ./gradlew to build the Android APK.", Evidence: "HIDDEN_EVIDENCE", Verification: core.VerificationRecorded})
	addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeEmployee, EmployeeID: "bot_frontend", Title: "HIDDEN_BOT", Content: "private"})
	p := &core.Project{ID: "semantic-different-project", Name: "other project", RootPath: t.TempDir(), Mode: core.ModeDirect}
	if err := s.UpsertProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: p.ID, Title: "HIDDEN_PROJECT", Content: "private"})
	addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "HIDDEN_ARCHIVED", Content: "obsolete", Verification: core.VerificationStale})
	alias := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Mobile release", Content: "assemble signed archive", Aliases: []string{"手机发布"}})
	if got := searchFixtureMemory(t, e, task, "安卓怎么打包"); len(got) != 0 {
		t.Fatalf("disabled baseline unexpectedly matched: %+v", got)
	}
	calls, encodedGradle := 0, 0
	e.opts.MemorySemantic = newMemorySemantic(func(_ context.Context, input []string) ([][]float32, error) {
		calls++
		out := make([][]float32, len(input))
		for i, text := range input {
			if strings.Contains(text, "HIDDEN_") {
				t.Errorf("encoder received unauthorized input or evidence")
			}
			switch {
			case strings.Contains(text, "Gradle wrapper"):
				encodedGradle++
				out[i] = []float32{1, 0}
			case strings.Contains(text, "安卓怎么打包"):
				out[i] = []float32{1, 0}
			default:
				out[i] = []float32{0, 1}
			}
		}
		return out, nil
	}, 0.9)
	for _, exact := range []struct{ query, id string }{{"Gradle wrapper", gradle.ID}, {":app:assembleDebug", gradle.ID}, {"手机怎么发布", alias.ID}} {
		rows := searchFixtureMemory(t, e, task, exact.query)
		if calls != 0 || len(rows) == 0 || rows[0].ID != exact.id || rows[0].Retrieval.Method != "keyword" {
			t.Fatalf("exact query %q did not preserve lexical result without encoding", exact.query)
		}
	}
	for _, query := range []string{"继续", "Bearer zzzzzzzzzzzzzzzzzzzzzzzz"} {
		searchFixtureMemory(t, e, task, query)
	}
	j := &job{taskID: task.ID}
	e.beginMemoryContext(j, sessionPlan{kind: sessionFresh})
	if _, err := e.prepareMemoryBoundary(context.Background(), j, task, &core.Project{ID: task.ProjectID, RootPath: t.TempDir()}, true); err != nil || calls != 0 {
		t.Fatalf("background/startup path touched encoder: %v", err)
	}
	for i := range 2 {
		rows := searchFixtureMemory(t, e, task, "安卓怎么打包")
		if len(rows) != 1 || rows[0].ID != gradle.ID || rows[0].Retrieval.Method != "semantic" || len(rows[0].Retrieval.MatchedTerms) != 0 || encodedGradle != 1 {
			t.Fatalf("hybrid attempt %d: unauthorized, unlabelled, uncached or incorrect result: %+v", i, rows)
		}
	}
	current, err := s.ReviewMemory(context.Background(), gradle.ID, task.ProjectID, gradle.Revision, core.VerificationValidated, "new evidence HIDDEN_EVIDENCE")
	if err != nil || current.Revision == gradle.Revision {
		t.Fatalf("fixture revision did not advance: %v", err)
	}
	rows := searchFixtureMemory(t, e, task, "安卓怎么打包")
	if len(rows) != 1 || rows[0].Revision != current.Revision || encodedGradle != 2 {
		t.Fatalf("reused a stale vector or row: %+v", rows)
	}
}

func TestMemorySemanticRechecksRevocationAfterEmbedding(t *testing.T) {
	e, s, task := memoryFixture(t)
	m := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Gradle project wrapper", Content: "fixture candidate"})
	calls := 0
	e.opts.MemorySemantic = newMemorySemantic(func(ctx context.Context, input []string) ([][]float32, error) {
		calls++
		if _, err := s.ReviewMemory(ctx, m.ID, m.ProjectID, m.Revision, core.VerificationStale, "retired during embedding"); err != nil {
			t.Fatal(err)
		}
		out := make([][]float32, len(input))
		for i, text := range input {
			if strings.HasPrefix(text, "query:") || strings.Contains(text, "fixture candidate") {
				out[i] = []float32{1, 0}
			} else {
				out[i] = []float32{0, 1}
			}
		}
		return out, nil
	}, 0.9)
	rows := searchFixtureMemory(t, e, task, "gradle wrapper")
	if calls == 0 || len(rows) != 0 {
		t.Fatalf("revoked weak lexical/semantic candidate returned: %+v", rows)
	}
}

func TestMemorySemanticTimeoutReturnsLexical(t *testing.T) {
	e, s, task := memoryFixture(t)
	m := addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "Gradle project wrapper", Content: "fixture candidate"})
	e.opts.MemorySemantic = newMemorySemantic(func(ctx context.Context, _ []string) ([][]float32, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}, 0.9)
	started := time.Now()
	rows := searchFixtureMemory(t, e, task, "gradle wrapper")
	if len(rows) != 1 || rows[0].ID != m.ID || rows[0].Retrieval.Method != "keyword" || time.Since(started) < 950*time.Millisecond || time.Since(started) > 2*time.Second {
		t.Fatalf("bad fallback after %v: %+v", time.Since(started), rows)
	}
}

func TestMemorySemanticLoopbackContract(t *testing.T) {
	if off, err := NewLoopbackMemorySemantic("", "", .9); err != nil || off != nil {
		t.Fatalf("default lane enabled: %v", err)
	}
	for _, addr := range []string{"localhost:34000", "example.org:80", "0.0.0.0:8080", "127.0.0.1:0", "http://127.0.0.1:80", "[fe80::1]:8080"} {
		if _, err := NewLoopbackMemorySemantic(addr, "e5", .9); err == nil {
			t.Fatalf("accepted nonliteral or nonloopback addr %q", addr)
		}
	}
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetCalls.Add(1)
		w.WriteHeader(500)
	}))
	defer target.Close()
	t.Setenv("HTTP_PROXY", target.URL)
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string
			Input []string
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Model != "e5" || len(req.Input) != 1 {
			w.WriteHeader(400)
			return
		}
		switch req.Input[0] {
		case "redirect":
			http.Redirect(w, r, target.URL, 307)
		case "wrong-model":
			fmt.Fprint(w, `{"model":"other","data":[{"index":0,"embedding":[1,0]}]}`)
		case "missing-index":
			fmt.Fprint(w, `{"model":"e5","data":[{"embedding":[1,0]}]}`)
		default:
			fmt.Fprint(w, `{"model":"e5","data":[{"index":0,"embedding":[1,0]}]}`)
		}
	}))
	defer svr.Close()
	enc, err := NewLoopbackMemorySemantic(svr.Listener.Addr().String(), "e5", .9)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"redirect", "wrong-model", "missing-index"} {
		if _, err := enc.embed(context.Background(), []string{invalid}); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	if v, err := enc.embed(context.Background(), []string{"valid"}); err != nil || len(v) != 1 || targetCalls.Load() != 0 {
		t.Fatalf("loopback/proxy contract not preserved: %v / %v", v, err)
	}
	bad := [][][]float32{{{0, 0}}, {{1, 0}, {1, 0, 0}}}
	for _, v := range bad {
		if normalizeMemoryVectors(v, nil) {
			t.Fatal(errors.New("accepted zero or mixed embedding dimensions"))
		}
	}
}

func TestMemorySemanticRejectsHighScoresWithoutSeparation(t *testing.T) {
	sem := newMemorySemantic(func(_ context.Context, input []string) ([][]float32, error) {
		out := make([][]float32, len(input))
		out[0] = []float32{1, 0}
		for i := 1; i < len(out); i++ {
			out[i] = []float32{0.87, 0.49}
		}
		return out, nil
	}, DefaultMemorySemanticFloor)
	var candidates []core.MemoryEntry
	for i := range 7 {
		candidates = append(candidates, core.MemoryEntry{ID: fmt.Sprint(i), Revision: 1, Title: "fixture"})
	}
	if hits := sem.rank(context.Background(), "unrelated", candidates); len(hits) != 0 {
		t.Fatal("high but indistinguishable similarities must not produce semantic hits")
	}
}

func TestMemorySemanticVisibleSetCapFallsBackWithoutEncoding(t *testing.T) {
	e, s, task := memoryFixture(t)
	for i := range store.MaxSemanticMemoryCandidates + 1 {
		addSemanticMemory(t, s, core.MemoryEntry{Scope: core.ScopeProject, ProjectID: task.ProjectID, Title: "fixture candidates", Content: fmt.Sprintf("unique semantic card %d", i)})
	}
	e.opts.MemorySemantic = newMemorySemantic(func(_ context.Context, _ []string) ([][]float32, error) {
		t.Fatal("over-cap candidate set reached encoder")
		return nil, nil
	}, DefaultMemorySemanticFloor)
	if rows := searchFixtureMemory(t, e, task, "安卓怎么打包"); len(rows) != 0 {
		t.Fatal("over-cap search did not preserve empty lexical result")
	}
}
