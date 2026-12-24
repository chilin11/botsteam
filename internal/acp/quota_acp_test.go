package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACPQuotaManualRetry(t *testing.T) {
	for _, mode := range []string{"ok", "withdrawn", "old", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			m, h, home := quotaAccount(t, "1.6.3")
			cache := seedQuotaCache(t, h)
			if _, err := h.RetryQuotaViaACP(t.Context()); err == nil {
				t.Fatal("retry accepted without failure")
			}
			cache.LastError = &quotaTimedOut
			cache.LastAttemptAt = time.Now().UTC()
			if err := h.writeQuotaLocked(cache); err != nil {
				t.Fatal(err)
			}
			if !h.Status().ACPQuotaRetry {
				t.Fatal("retry not available")
			}
			log := filepath.Join(t.TempDir(), "quota")
			m.testCommand = func(args ...string) *exec.Cmd {
				if len(args) != 3 || args[0] != "--include-default-customizations=false" || args[1] != "--log-file" || filepath.Dir(filepath.Dir(args[2])) != filepath.Join(home, "tmp") {
					panic("unexpected launch")
				}
				cmd := exec.Command(os.Args[0], "-test.run=^TestFakeAgent$")
				cmd.Env = append(os.Environ(), "ACPTEST_FAKE_AGENT=1", "ACPTEST_FAKE_LOG="+log, "ACPTEST_QUOTA_MODE="+mode, "ACPTEST_PROMPT_TRACE="+log+".trace")
				return cmd
			}
			_, release, err := h.leaseAccountForRuntime(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			q, err := h.RetryQuotaViaACP(t.Context())
			if err != nil || !q.LastViaACP || h.Status().ACPQuotaRetry {
				t.Fatalf("retry state: %+v %v", q, err)
			}
			if _, err := h.RetryQuotaViaACP(t.Context()); err == nil {
				t.Fatal("repeated ACP retry")
			}
			raw, readErr := os.ReadFile(log + ".trace")
			if mode == "withdrawn" || mode == "old" {
				if !os.IsNotExist(readErr) || q.LastError == nil || q.LastError.ReasonCode != quotaCommandUnavailable.ReasonCode || !q.CheckedAt.Equal(cache.CheckedAt) {
					t.Fatalf("unadvertised command or lost cache: %s %+v", raw, q)
				}
				return
			}
			if readErr != nil || strings.Count(string(raw), "\n") != 1 || !strings.Contains(string(raw), `"text":"/usage"`) {
				t.Fatalf("unexpected prompt: %s %v", raw, readErr)
			}
			newSession, err := os.ReadFile(log + ".session_new")
			if err != nil || !strings.Contains(string(newSession), `"mcpServers":[]`) || strings.Contains(string(newSession), "systemPrompt") {
				t.Fatal("unsafe session", err)
			}
			if _, err := os.Stat(log + ".session_close"); err != nil {
				t.Fatal("session not closed", err)
			}
			if mode == "cancel" {
				if q.LastError == nil || !q.CheckedAt.Equal(cache.CheckedAt) {
					t.Fatal("partial result published")
				}
				return
			}
			if q.LastError != nil || q.Status != "ok" || len(q.Groups) != 1 || len(q.Groups[0].Buckets) != 2 {
				t.Fatalf("bad result %+v", q)
			}
			b := q.Groups[0].Buckets
			if b[0].WindowMins != 300 || b[0].RemainingPercent != 67 || b[0].ResetsAt == nil || b[0].ResetsAt.Format(time.RFC3339) != "2027-02-01T12:00:00Z" || b[1].Window != "weekly" || b[1].RemainingPercent != 12.5 {
				t.Fatal(b)
			}
		})
	}
}

func TestACPQuotaLocalTimeLayout(t *testing.T) {
	const report = `### Session
- Context: 73%
### Quota
- **Gemini Models**
  - Weekly Limit Remaining: 42% (resets 2026-12-27 14:00 PST)
  - Five Hour Limit Remaining: 100% (resets 2026-12-23 22:10 PST)
- **Claude and GPT models**
  - Weekly Limit Remaining: 100%
  - Five Hour Limit Remaining: 100%`
	groups := parseACPQuota(report)
	if len(groups) != 2 || len(groups[0].Buckets) != 2 || len(groups[1].Buckets) != 2 || groups[0].Buckets[1].RemainingPercent != 42 {
		t.Fatalf("lost account windows: %+v", groups)
	}
	reset := groups[0].Buckets[0].ResetsAt
	local := time.Date(2026, time.December, 23, 22, 10, 0, 0, time.Local)
	if zone, _ := local.Zone(); zone == "PST" {
		if reset == nil || !reset.Equal(local) || reset.Location() != time.UTC {
			t.Fatal("wrong local reset", reset)
		}
	} else if reset != nil {
		t.Fatal("guessed nonlocal time zone", reset)
	}
	unknown := parseACPQuota(strings.ReplaceAll(report, " PST)", " ZZZ)"))
	if len(unknown) != 2 || unknown[0].Buckets[0].ResetsAt != nil {
		t.Fatal("unknown zone must omit only reset time")
	}
	multiWord := parseACPQuota(strings.ReplaceAll(report, " PST)", " Pacific Standard Time)"))
	if len(multiWord) != 2 || multiWord[0].Buckets[0].RemainingPercent != 100 || multiWord[0].Buckets[0].ResetsAt != nil {
		t.Fatalf("multi-word zone must preserve quota and omit unknown reset: %+v", multiWord)
	}
}

func TestACPQuotaAllModelsAndOffsets(t *testing.T) {
	const report = `### Quota
- **All Models**
  - Five Hour Limit Remaining: 80% (resets 2026-12-23 22:00 +08:00)
  - Weekly Limit Remaining: 55% (resets 2026-12-27 10:00 GMT)`
	groups := parseACPQuota(report)
	if len(groups) != 1 || groups[0].Name != "All Models" || len(groups[0].Buckets) != 2 {
		t.Fatalf("all models group: %+v", groups)
	}
	b := groups[0].Buckets
	if b[0].ID != "all-5h" || b[0].ResetsAt == nil || b[0].ResetsAt.Format(time.RFC3339) != "2026-12-23T14:00:00Z" {
		t.Fatalf("offset reset: %+v", b[0])
	}
	if b[1].ID != "all-weekly" || b[1].ResetsAt == nil || b[1].ResetsAt.Format(time.RFC3339) != "2026-12-27T10:00:00Z" {
		t.Fatalf("gmt reset: %+v", b[1])
	}
}

func TestACPQuotaFailClosed(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.6.3")
	for _, reason := range []string{"not_signed_in", "no_metered_quota", "runtime_too_old", ""} {
		if h.canRetryQuotaViaACP(&QuotaSnapshot{ReasonCode: reason}, "1.6.3") {
			t.Fatal(reason)
		}
	}
	if h.canRetryQuotaViaACP(&QuotaSnapshot{ReasonCode: "timeout"}, "1.5.30") {
		t.Fatal("unsupported version")
	}
	m.pool.mu.Lock()
	h.quotaFlight = &quotaFlight{waiters: 1, done: make(chan struct{})}
	m.pool.mu.Unlock()
	if _, err := h.RetryQuotaViaACP(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatal("joined CLI as ACP", err)
	}
	q := &quotaUpdates{wake: make(chan struct{}, 1)}
	q.handle("session/update", json.RawMessage(`{"sessionId":"other","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"usage"}]}}`), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if q.begin(ctx, "own", nil) {
		t.Fatal("foreign command list")
	}
	const header = "### Quota\n- **Gemini Models**\n"
	const row = "  - Weekly Limit Remaining: 90%\n"
	for _, bad := range []string{"### Session\n" + row, header + row + row, header + "  - Weekly Limit Remaining: 101%", header + "  - Weekly Limit Remaining: 90% (resets 2027-02-31 12:00 UTC)", "### Quota\n- **Other**\n" + row} {
		if len(parseACPQuota(bad)) != 0 {
			t.Fatal("invalid quota accepted", bad)
		}
	}
}
