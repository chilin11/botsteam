package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func TestServiceTierSnapshotEnvAndCacheAreIndependentPerBot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	models := func(wire string) {
		t.Helper()
		body := `{"providers":{"p":{"api":"openai-responses","baseUrl":"http://127.0.0.1:9/v1","apiKey":"fixture","models":[{"id":"gpt-5.4","botsteam":{"serviceTier":{"mode":"` + wire + `","verification":"user-tested"}}}]}}}`
		if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	models("fast")
	first, err := piruntime.ResolveServiceTier(dir, "p", "gpt-5.4", "fast")
	if err != nil {
		t.Fatal(err)
	}
	models("priority")
	second, err := piruntime.ResolveServiceTier(dir, "p", "gpt-5.4", "default")
	if err != nil {
		t.Fatal(err)
	}
	third, err := piruntime.ResolveServiceTier(dir, "p", "gpt-5.4", "auto")
	if err != nil {
		t.Fatal(err)
	}
	if first.Wire != "fast" || second.Wire != "default" || third.Wire != "default" {
		t.Fatalf("snapshot mutated or inherited: %+v %+v %+v", first, second, third)
	}
	env := map[string]string{"BOTSTEAM_CACHE_KEY": "stable", "BOTSTEAM_SERVICE_TIER": "inherited-fast"}
	serviceTierEnv(env, third, "p", "gpt-5.4")
	if env["BOTSTEAM_SERVICE_TIER"] != "default" || env["BOTSTEAM_CACHE_KEY"] != "stable" {
		t.Fatal("legacy auto inherited process/provider Fast or changed cache")
	}
	serviceTierEnv(env, first, "p", "gpt-5.4")
	if env["BOTSTEAM_SERVICE_TIER"] != "fast" {
		t.Fatal("frozen Run lost wire tier")
	}
	unsupported, err := piruntime.ResolveServiceTier(dir, "p", "claude-sonnet", "default")
	if err != nil {
		t.Fatal(err)
	}
	serviceTierEnv(env, unsupported, "p", "claude-sonnet")
	if env["BOTSTEAM_SERVICE_TIER"] != "" || env["BOTSTEAM_CACHE_KEY"] != "stable" {
		t.Fatal("off injected a tier into a non-GPT model or changed cache")
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "tiers.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi", AgentDir: dir, SessionDir: t.TempDir()})
	defer e.Close(ctx)
	emp, _ := db.GetEmployee(ctx, "bot_frontend")
	emp.ProviderID = "p"
	emp.ModelID = "gpt-5.4"
	emp.ThinkingLevel = "high"
	task := &core.Task{ID: "task_tier_cache", ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Channel: core.ChannelDirect, Title: "fixed fixture"}
	root := t.TempDir()
	p, _ := db.GetProject(ctx, task.ProjectID)
	before, _, _, err := e.assemble(ctx, task, p, emp, root)
	if err != nil {
		t.Fatal(err)
	}
	key := promptCacheKey(emp, before.system)
	plan := e.planSession(ctx, task, emp)
	emp.ServiceTier = "fast"
	after, _, _, err := e.assemble(ctx, task, p, emp, root)
	if err != nil {
		t.Fatal(err)
	}
	next := e.planSession(ctx, task, emp)
	if before.system != after.system || before.full != after.full || key != promptCacheKey(emp, after.system) || plan.dir != next.dir {
		t.Fatal("Fast changed prompt/history/cache identity")
	}
}

func TestServiceTierObservationsAreFrozenBoundedAndConservative(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "tiers.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi", AgentDir: t.TempDir()})
	defer e.Close(ctx)
	task := &core.Task{ID: "task_tiers", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "fixture"}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run_tier_a", "run_tier_b"} {
		if err = db.CreateRun(ctx, &core.Run{ID: id, TaskID: task.ID, EmployeeID: task.AssignedEmployeeID, ModelID: "gpt-5.4", Status: core.RunStarting}); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := piruntime.ServiceTierSnapshot{Preference: "fast", Wire: "fast"}
	end, err := e.beginServiceTierRun(ctx, task.ID, "run_tier_a", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	endOther, err := e.beginServiceTierRun(ctx, task.ID, "run_tier_b", piruntime.ServiceTierSnapshot{Preference: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	defer endOther()
	post := func(call int, phase, actual string) error {
		return e.RecordServiceTierObservation(ctx, task.ID, "run_tier_a", piruntime.ServiceTierObservation{Call: call, Phase: phase, Requested: "fast", Actual: actual})
	}
	if err = post(1, "confirmed", "fast"); err == nil {
		t.Fatal("confirmation without request accepted")
	}
	if err = e.RecordServiceTierObservation(ctx, task.ID, "run_tier_b", piruntime.ServiceTierObservation{Call: 1, Phase: "requested", Requested: "fast"}); err == nil {
		t.Fatal("Fast inherited by auto Run")
	}
	for _, o := range []struct {
		call          int
		phase, actual string
	}{{1, "requested", ""}, {1, "confirmed", "default"}, {1, "requested", ""}, {1, "confirmed", "fast"}, {2, "requested", ""}, {2, "confirmed", "priority"}, {3, "requested", ""}, {129, "unknown", ""}, {129, "unknown", ""}} {
		if err = post(o.call, o.phase, o.actual); err != nil {
			t.Fatal(err)
		}
	}
	if err = post(130, "unknown", ""); err == nil {
		t.Fatal("unbounded call accepted")
	}
	if err = post(4, "confirmed", "provider-secret"); err == nil {
		t.Fatal("arbitrary body text accepted")
	}
	end()
	if err = post(4, "requested", ""); err == nil {
		t.Fatal("settled Run accepted telemetry")
	}
	events, err := db.ListEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, event := range events {
		if event.RunID != "run_tier_a" {
			continue
		}
		counts[event.Type]++
		if strings.Contains(event.Payload, "secret") {
			t.Fatal("secret telemetry")
		}
		if event.Type == "service_tier_confirmed" {
			var o piruntime.ServiceTierObservation
			json.Unmarshal([]byte(event.Payload), &o)
			if o.Call != 2 || o.Actual != "priority" {
				t.Fatal("mixed/fallback request overclaimed Fast")
			}
		}
	}
	for kind, want := range map[string]int{"service_tier_config": 1, "service_tier_requested": 3, "service_tier_confirmed": 1, "service_tier_fallback": 1, "service_tier_unknown": 2} {
		if counts[kind] != want {
			t.Fatalf("%s count=%d, want %d (%v)", kind, counts[kind], want, counts)
		}
	}
}
