package acp

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Explicit opt-in only. Requires a prior failed CLI check on the selected account.
func TestRealAgyACPQuotaRetry(t *testing.T) {
	data := os.Getenv("BOTSTEAM_REAL_AGY_ACP_QUOTA_DATA")
	if data == "" {
		t.Skip("set BOTSTEAM_REAL_AGY_ACP_QUOTA_DATA for a single isolated /usage check")
	}
	m := NewManager(data)
	m.RequireIsolatedAccounts()
	h, err := m.activeHandle("", false)
	if err != nil || !h.Status().ACPQuotaRetry {
		t.Fatal("no eligible failed CLI check")
	}
	start := time.Now()
	q, err := h.RetryQuotaViaACP(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ACP quota elapsed=%s groups=%d viaACP=%t checked=%s", time.Since(start), len(q.Groups), q.LastViaACP, q.CheckedAt)
	if q.LastError != nil {
		t.Fatal("stale data:", q.LastError.ReasonCode)
	}
	if q.Status != "ok" || !q.LastViaACP || q.CheckedAt.Before(start) || len(q.Groups) == 0 {
		t.Fatal("no fresh ACP result:", q.ReasonCode)
	}
}

func TestRealAgyQuota(t *testing.T) {
	data := os.Getenv("BOTSTEAM_REAL_AGY_QUOTA_DATA")
	if data == "" {
		t.Skip("set BOTSTEAM_REAL_AGY_QUOTA_DATA to query the selected isolated account")
	}
	m := NewManager(data)
	m.RequireIsolatedAccounts()
	start := time.Now()
	quota, err := m.RefreshNativeQuota(t.Context(), true)
	t.Logf("quota elapsed=%s version=%s status=%s groups=%d checked=%s", time.Since(start), quota.Version, quota.Status, len(quota.Groups), quota.CheckedAt)
	if err != nil {
		t.Fatal(err)
	}
	if quota.LastError != nil {
		t.Fatalf("cached result, last error: %s", quota.LastError.ReasonCode)
	}
	if quota.Status != "ok" || quota.CheckedAt.Before(start) {
		t.Fatalf("no fresh quota: %s", quota.ReasonCode)
	}
}

// Time the official CLI twice without updating the cache or sending a prompt.
func TestRealAgyQuotaConcurrency(t *testing.T) {
	data := os.Getenv("BOTSTEAM_REAL_AGY_QUOTA_COMPARE_DATA")
	if data == "" {
		t.Skip("set BOTSTEAM_REAL_AGY_QUOTA_COMPARE_DATA to compare idle and concurrent usage")
	}
	m := NewManager(data)
	m.RequireIsolatedAccounts()
	path, version, err := m.Executable()
	if err != nil || !SupportsQuota(version) {
		t.Fatal("managed quota runtime unavailable")
	}
	account, err := m.activeHandle("", false)
	if err != nil || !account.ManagedQuota() {
		t.Fatal("select a managed account with native quota support")
	}
	probe := func(t *testing.T, mode string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), quotaTimeout)
		defer cancel()
		start := time.Now()
		h, release, err := account.leaseAccountForRuntime(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		leased := time.Now()
		var launched time.Time
		m.testQuotaProcess = func(cmd *exec.Cmd) (quotaProcess, error) {
			p, err := h.startAccountProcess(cmd)
			launched = time.Now()
			return p, err
		}
		groups, failure, err := h.probeQuota(ctx, path)
		m.testQuotaProcess = nil
		if !launched.IsZero() {
			t.Logf("%s agy=%s lease=%s prepare=%s CLI+cleanup=%s groups=%d", mode, version, leased.Sub(start), launched.Sub(leased), time.Since(launched), len(groups))
		}
		if err != nil || failure != nil || len(groups) == 0 {
			t.Errorf("%s: %v %v", mode, err, failure)
		}
	}
	t.Run("idle", func(t *testing.T) { probe(t, "idle") })
	t.Run("concurrent", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		h, release, err := account.leaseAccountForRuntime(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		work := t.TempDir()
		p, err := h.start(ctx, work, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := p.stop(); err != nil {
				t.Error(err)
			}
		}()
		var res newSessionResult
		start := time.Now()
		written, done := make(chan struct{}), make(chan error, 1)
		go func() {
			done <- p.conn.callWritten(ctx, "session/new", map[string]any{"cwd": work, "mcpServers": []any{}}, &res, func() { close(written) }, nil)
		}()
		<-written
		select {
		case err = <-done:
			if err != nil {
				t.Fatal(startupFailure(err))
			}
			t.Logf("session opened in %s", time.Since(start))
			probe(t, "session open")
		case <-time.After(2 * time.Second):
			probe(t, "session opening")
			err = <-done
			t.Logf("session/new elapsed=%s", time.Since(start))
			if err != nil {
				t.Fatal(startupFailure(err))
			}
		}
		if p.close {
			if err := p.conn.Call(ctx, "session/close", map[string]string{"sessionId": res.SessionID}, nil); err != nil {
				t.Error(startupFailure(err))
			}
		}
	})
}

// Probe opening and restoring the same session without sending a model prompt.
func TestRealAgySessionStartup(t *testing.T) {
	data := os.Getenv("BOTSTEAM_REAL_AGY_STARTUP_DATA")
	if data == "" {
		t.Skip("set BOTSTEAM_REAL_AGY_STARTUP_DATA to exercise real ACP startup")
	}
	m := NewManager(data)
	m.RequireIsolatedAccounts()
	cfg := piruntime.Config{WorkDir: t.TempDir(), ProviderID: ProviderID, ModelID: os.Getenv("BOTSTEAM_REAL_AGY_MODEL"), SessionDir: filepath.Join(t.TempDir(), "private-history"), SessionID: "bt-startup-probe"}
	var id string
	for turn := range 3 {
		start := time.Now()
		cfg.OnStartupPhase = func(phase string) { t.Logf("turn %d +%s %s", turn+1, time.Since(start), phase) }
		b, err := m.open(t.Context(), cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("turn %d startup=%s resumed=%t", turn+1, time.Since(start), b.resumed)
		if err := b.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if turn > 0 && (!b.resumed || b.sessionID != id) {
			t.Fatalf("turn %d lost the native session", turn+1)
		}
		id = b.sessionID
	}
}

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
	sessions := filepath.Join(t.TempDir(), "private-history")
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
		t.Cleanup(func() {
			if client != nil {
				client.Close()
				cancel()
			}
		})
		start := time.Now()
		if err = client.Start(ctx); err != nil {
			t.Fatal(turn, err)
		}
		if _, err = client.ConfirmStartup(ctx); err != nil {
			t.Fatal(turn, err)
		}
		t.Logf("turn %d startup=%s resumed=%t", turn+1, time.Since(start), b.resumed)
		if turn > 0 && !b.resumed {
			t.Fatalf("turn %d did not resume the native session", turn+1)
		}
		mounts = append(mounts, b.m.profileDir())
		before := int64(-1)
		if db, ok := openSteps(b.m.sessionDB(b.sessionID)); ok {
			_ = db.QueryRow(`SELECT coalesce(max(rowid), -1) FROM gen_metadata`).Scan(&before)
			db.Close()
		}
		events := make(chan piruntime.EventRecord, 64)
		client.SubscribeEvents(events)
		sent := time.Now()
		if _, err = client.Prompt(ctx, prompt); err != nil {
			t.Fatal(turn, err)
		}
		text, finalErr := client.FinalResult(ctx)
		client.UnsubscribeEvents(events)
		close(events)
		for event := range events {
			if event.Type == "message_update" && bytes.Contains(event.Raw, []byte(`"type":"text_delta"`)) {
				t.Logf("turn %d first text after prompt=%s", turn+1, event.Timestamp.Sub(sent))
				break
			}
		}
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
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		client = nil
		cancel()
	}
	if mounts[0] != mounts[len(mounts)-1] {
		t.Errorf("account HOME moved between Runs: %v", mounts)
	}
}
