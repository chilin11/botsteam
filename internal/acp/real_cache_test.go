package acp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Opt-in, uses the selected REAL isolated account and spends a little quota:
//
//	BOTSTEAM_REAL_AGY_DATA=<BotsTeam data dir> go test -run TestRealAgyResumeReusesPromptCache -v ./internal/acp
//
// Each turn is a separate agy process, a fresh account-vault lease and a
// session/resume, exactly like separate BotsTeam Runs. The first generation of
// every resumed turn must read the cached prefix (it was a full miss while the
// vault mountpoint, and so agy's system prompt, changed per lease).
func TestRealAgyResumeReusesPromptCache(t *testing.T) {
	data := os.Getenv("BOTSTEAM_REAL_AGY_DATA")
	if data == "" {
		t.Skip("set BOTSTEAM_REAL_AGY_DATA to run against the selected real Antigravity account")
	}
	model := os.Getenv("BOTSTEAM_REAL_AGY_MODEL")
	if model == "" {
		model = "gemini-4-neon-low"
	}
	m := NewManager(data)
	m.RequireIsolatedAccounts()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "notes.txt"), []byte("cache probe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions := t.TempDir()
	prompts := []string{
		"Reply with exactly: one. Do not use any tools.",
		"Reply with exactly: two. Do not use any tools.",
		"Reply with exactly: three. Do not use any tools.",
	}
	var mounts []string
	for turn, prompt := range prompts {
		var b *bridge
		cfg := piruntime.Config{WorkDir: work, ProviderID: ProviderID, ModelID: model, SystemPrompt: "BotsTeam cache probe.", SessionDir: sessions, SessionID: "bt-cache-probe"}
		cfg.TransportFactory = func(ctx context.Context, cfg piruntime.Config, _ io.Writer) (piruntime.ProcessTransport, error) {
			opened, err := m.open(ctx, cfg, nil)
			b = opened
			return opened, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		client, err := piruntime.NewClient(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err = client.Start(ctx); err != nil {
			t.Fatal(turn, err)
		}
		if _, err = client.ConfirmStartup(ctx); err != nil {
			t.Fatal(turn, err)
		}
		if turn > 0 && !b.resumed {
			t.Fatalf("turn %d did not resume the native session", turn+1)
		}
		mounts = append(mounts, b.m.profileDir())
		before := int64(-1)
		if db, ok := openSteps(b.m.sessionDB(b.sessionID)); ok {
			_ = db.QueryRow(`SELECT coalesce(max(rowid), -1) FROM gen_metadata`).Scan(&before)
			db.Close()
		}
		if _, err = client.Prompt(ctx, prompt); err != nil {
			t.Fatal(turn, err)
		}
		text, finalErr := client.FinalResult(ctx)
		if finalErr != nil {
			t.Fatal(turn, finalErr)
		}
		_ = client.WaitSettled(ctx)
		stats, statsErr := client.GetSessionStats(ctx)
		db, ok := openSteps(b.m.sessionDB(b.sessionID))
		if !ok {
			t.Fatal("session records missing")
		}
		rows, err := db.Query(`SELECT rowid, data FROM gen_metadata WHERE rowid > ? ORDER BY rowid`, before)
		if err != nil {
			t.Fatal(err)
		}
		first := true
		for rows.Next() {
			var row int64
			var raw []byte
			if rows.Scan(&row, &raw) != nil {
				continue
			}
			rec, ok := parseGeneration(row, raw)
			if !ok || len(rec.usages) == 0 {
				continue
			}
			u := rec.usages[0]
			t.Logf("turn %d gen row %d: uncached=%d cacheRead=%d output=%d context=%d/%d", turn+1, row, u.input, u.cacheRead, u.output, rec.ctxUsed, rec.ctxSize)
			if first && turn > 0 && u.cacheRead < u.input {
				t.Errorf("turn %d first request mostly missed the cache: uncached=%d cacheRead=%d", turn+1, u.input, u.cacheRead)
			}
			first = false
		}
		rows.Close()
		db.Close()
		t.Logf("turn %d reply=%q session stats=%+v err=%v", turn+1, text, stats, statsErr)
		client.Close()
		cancel()
	}
	if mounts[0] != mounts[len(mounts)-1] {
		t.Errorf("account HOME moved between Runs: %v", mounts)
	}
}
