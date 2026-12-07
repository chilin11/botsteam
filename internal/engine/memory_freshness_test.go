package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestMemoryFreshnessFlagsMissingProjectPathsAndAge(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "app.js"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	stale := core.MemoryEntry{ProjectID: "p", Verification: core.VerificationValidated, UpdatedAt: now,
		Content: "源码在" + filepath.Join(root, "BotsTeamAPP") + " 下；入口 web/app.js，旧入口 web/legacy.js。参考 https://github.com/x/y/README.md 与 botsteam/internal/core，~/.local/share/tool/bin。"}
	f := memoryFreshnessOf(stale, "p", root, now)
	if f == nil || strings.Join(f.MissingPaths, ",") != "BotsTeamAPP,web/legacy.js" || f.UnverifiedDays != 0 {
		t.Fatalf("freshness = %+v", f)
	}
	if memoryFreshnessOf(stale, "other", root, now) != nil {
		t.Fatal("another project's paths were judged against this root")
	}
	fresh := core.MemoryEntry{ProjectID: "p", Verification: core.VerificationRecorded, UpdatedAt: now.Add(-10 * 24 * time.Hour), Content: "Use web/app.js."}
	if f := memoryFreshnessOf(fresh, "p", root, now); f != nil {
		t.Fatalf("fresh memory flagged: %+v", f)
	}
	fresh.UpdatedAt = now.Add(-120 * 24 * time.Hour)
	if f := memoryFreshnessOf(fresh, "p", root, now); f == nil || f.UnverifiedDays < 119 {
		t.Fatalf("long-unverified Bot record not flagged: %+v", f)
	}
	items := freshFirst([]core.MemoryEntry{stale, {ID: "ok", ProjectID: "p", Verification: core.VerificationValidated, Content: "web/app.js"}}, func(m core.MemoryEntry) *memoryFreshness { return memoryFreshnessOf(m, "p", root, now) })
	if items[0].memory.ID != "ok" || items[1].freshness == nil {
		t.Fatalf("automatic slots must prefer unflagged memories: %+v", items)
	}
}

// memory_save consolidates at write time: a near duplicate is not saved and
// points to replaces_id; a related record is returned next to the new one.
func TestMemorySaveConsolidatesWithExistingRecords(t *testing.T) {
	e, _, parent, _ := planFixture(t)
	ctx := context.Background()
	save := func(args string) map[string]any {
		t.Helper()
		out, err := e.RuntimeTool(ctx, parent.ID, "memory_save", json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)
	}
	first := save(`{"title":"Browser guest user agent must stay real Chromium","content":"Do not override the guest webContents user agent with a hand-written Chrome string; client hints would mismatch.","scope":"project"}`)
	if first["ok"] != true {
		t.Fatalf("first save: %+v", first)
	}
	dup := save(`{"title":"Browser guest user agent must stay real Chromium","content":"Never override the guest webContents user agent with a hand-written Chrome string, client hints mismatch.","scope":"project"}`)
	if dup["ok"] != false || dup["status"] != "similar_exists" || dup["existing"].(map[string]any)["id"] != first["id"] || !strings.Contains(dup["hint"].(string), "replaces_id") {
		t.Fatalf("near duplicate saved: %+v", dup)
	}
	related := save(`{"title":"Browser guest user agent should look like Chrome","content":"Keep a Chrome-style user agent for site compatibility.","scope":"project"}`)
	cards, _ := related["related"].([]map[string]any)
	if related["ok"] != true || len(cards) != 1 || cards[0]["id"] != first["id"] || !strings.Contains(related["hint"].(string), "contradicts") {
		t.Fatalf("related record not surfaced: %+v", related)
	}
	fix := save(`{"title":"Browser guest user agent must stay real Chromium","content":"Never override the guest webContents user agent; keep Chromium's own.","scope":"project","replaces_id":"` + first["id"].(string) + `","expected_revision":1}`)
	if fix["status"] == "similar_exists" {
		t.Fatalf("explicit correction was blocked: %+v", fix)
	}
}
