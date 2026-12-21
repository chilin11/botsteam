package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func TestCacheWindowLearnsFromObservedGaps(t *testing.T) {
	now := time.Now().UTC()
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	cases := []struct {
		name    string
		samples []cacheSample
		want    time.Duration
	}{
		{"no data", nil, cacheWindowDefault},
		{"warm long gap", []cacheSample{{At: at(time.Hour), GapMS: (40 * time.Minute).Milliseconds(), Warm: true}}, 40 * time.Minute},
		{"capped", []cacheSample{{At: at(time.Hour), GapMS: (3 * time.Hour).Milliseconds(), Warm: true}}, cacheWindowMax},
		{"short warm keeps the default floor", []cacheSample{{At: at(time.Hour), GapMS: time.Minute.Milliseconds(), Warm: true}}, cacheWindowDefault},
		{"later cold refutes a longer warm gap", []cacheSample{
			{At: at(2 * time.Hour), GapMS: (40 * time.Minute).Milliseconds(), Warm: true},
			{At: at(time.Hour), GapMS: (20 * time.Minute).Milliseconds()},
			{At: at(30 * time.Minute), GapMS: (10 * time.Minute).Milliseconds(), Warm: true},
		}, 10 * time.Minute},
		{"no caching at all", []cacheSample{{At: at(time.Hour), GapMS: (2 * time.Minute).Milliseconds()}}, 0},
		{"expired samples ignored", []cacheSample{{At: at(8 * 24 * time.Hour), GapMS: (2 * time.Minute).Milliseconds()}}, cacheWindowDefault},
	}
	for _, tc := range cases {
		if got := windowFrom(tc.samples, now); got != tc.want {
			t.Errorf("%s: window = %v, want %v", tc.name, got, tc.want)
		}
	}

	dir := t.TempDir()
	c := newCacheWindows(dir)
	c.expect("run-1", "p\x00m", now.Add(-30*time.Minute))
	c.sent("run-1", now)
	c.observe("run-1", parseCacheObservation(`{"settled":true,"call":2,"tokens":{"input":10,"cacheRead":90000}}`), now) // not the first call
	c.observe("run-1", parseCacheObservation(`{"settled":true,"call":1,"tokens":{"input":800,"cacheRead":90000}}`), now)
	c.observe("run-1", parseCacheObservation(`{"settled":true,"call":1,"tokens":{"input":800,"cacheRead":90000}}`), now) // probe consumed once
	c.observe("run-2", parseCacheObservation(`{"settled":true,"call":1,"tokens":{"input":800,"cacheRead":90000}}`), now) // never expected
	if got := newCacheWindows(dir).window("p\x00m", now); got < 29*time.Minute || got > 31*time.Minute {
		t.Fatalf("learned window not persisted: %v", got)
	}
	if got := len(c.samples["p\x00m"]); got != 1 {
		t.Fatalf("samples = %d, want exactly one per continued run", got)
	}
}

func TestCacheWindowDistinguishesUnknownReadFromZero(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		name, tokens string
		samples      int
		window       time.Duration
	}{
		{"missing read", `{"input":5000}`, 0, cacheWindowDefault},
		{"null read", `{"cacheWrite":5000,"cacheRead":null}`, 0, cacheWindowDefault},
		{"explicit zero", `{"input":5000,"cacheRead":0}`, 1, 0},
		{"explicit zero after write", `{"cacheWrite":5000,"cacheRead":0}`, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCacheWindows("")
			c.expect("run", "key", now.Add(-time.Minute))
			c.sent("run", now)
			c.observe("run", parseCacheObservation(`{"settled":true,"call":1,"tokens":`+tc.tokens+`}`), now)
			if n, w := len(c.samples["key"]), c.window("key", now); n != tc.samples || w != tc.window {
				t.Fatalf("samples=%d window=%s, want %d and %s", n, w, tc.samples, tc.window)
			}
		})
	}
}

// A member called again in a later Coordinator turn continues its session in
// this conversation only while the provider cache is expected to be warm.
func TestMemberSessionContinuesAcrossTurnsOnlyWhileCacheWarm(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(filepath.Join(t.TempDir(), "warm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := NewEngine(s, Options{PiPath: "/nonexistent/offline-pi", SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := s.GetEmployee(ctx, "bot_frontend")
	task := func(id, parent string) *core.Task {
		mode, assignee := core.ModeDirect, emp.ID
		if parent == "" {
			mode, assignee = core.ModeLeader, "bot_leader"
		}
		tk := &core.Task{ID: id, ProjectID: "proj_botsteam", ParentID: parent, AssignedEmployeeID: assignee, Mode: mode, Title: id}
		if err := s.CreateTask(ctx, tk); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	task("turn-one", "")
	first := task("member-turn-one", "turn-one")
	plan := e.planSession(ctx, first, emp)
	if plan.kind != sessionFresh {
		t.Fatal("first assignment must start fresh")
	}
	os.MkdirAll(plan.dir, 0o700)
	history := filepath.Join(plan.dir, "history_"+plan.id+".jsonl")
	os.WriteFile(history, []byte("{}"), 0o600)
	if err := plan.writeMarker(nextSessionMarker(first, plan, "", "", "", false)); err != nil {
		t.Fatal(err)
	}
	plan.release()
	if err := s.FinalizeTask(ctx, first.ID, "", core.TaskCompleted, core.RunSettled, "Built the page", "", nil); err != nil {
		t.Fatal(err)
	}

	task("turn-two", "")
	second := task("member-turn-two", "turn-two")
	warm := e.planSession(ctx, second, emp)
	if warm.kind != sessionNewTurn || warm.dir != plan.dir || warm.id != plan.id || warm.reason != "cache_warm" {
		t.Fatalf("warm cache should continue the same session: kind=%v reason=%s", warm.kind, warm.reason)
	}
	warm.release()

	// Ten minutes idle: colder than the 5-minute default.
	old := time.Now().Add(-10 * time.Minute)
	raw, _ := os.ReadFile(filepath.Join(plan.dir, markerFile))
	var marker sessionMarker
	json.Unmarshal(raw, &marker)
	marker.UpdatedAt = old.UTC().Format(time.RFC3339Nano)
	raw, _ = json.Marshal(marker)
	os.WriteFile(filepath.Join(plan.dir, markerFile), raw, 0o600)
	os.Chtimes(history, old, old)
	cold := e.planSession(ctx, second, emp)
	if cold.kind != sessionFresh || cold.id == plan.id || cold.reason != "cache_cold" {
		t.Fatalf("cold cache must start fresh instead of re-sending history: kind=%v reason=%s", cold.kind, cold.reason)
	}
	cold.release()

	// The same idle gap is still warm once this model proved a 30-minute cache.
	e.cacheWindows.samples[cacheModelKey(emp)] = []cacheSample{{At: time.Now().Add(-time.Hour), GapMS: (30 * time.Minute).Milliseconds(), Warm: true}}
	e.cacheWindows.loaded = true
	learned := e.planSession(ctx, second, emp)
	defer learned.release()
	if learned.kind != sessionNewTurn || learned.id != plan.id || learned.reason != "cache_warm" {
		t.Fatalf("learned window not applied: kind=%v reason=%s", learned.kind, learned.reason)
	}
}
