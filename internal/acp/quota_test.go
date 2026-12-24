package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/safefile"
)

const quotaFixture = `{"status":"SUCCESS","response":"raw response never returned","command":{"name":"usage","data":{"groups":[
{"name":"Claude and GPT models","buckets":[{"id":"3p-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]},
{"name":"All Models","buckets":[{"id":"enterprise","remaining_fraction":0.5,"reset_time":"1969-12-31T23:59:59Z"}]},
{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.4325,"reset_time":"2026-12-08T08:54:52+02:00"},
{"id":"gemini-5h","window":"5h","disabled":true,"remaining_fraction":0.9899,"reset_time":"2026-12-08T07:00:00Z"}]}
]}}}`

func TestParseQuotaUsage(t *testing.T) {
	groups, ok := parseQuotaUsage([]byte(quotaFixture))
	if !ok || len(groups) != 3 || groups[0].Name != "Gemini Models" || groups[1].Name != "Claude and GPT models" || groups[2].Name != "All Models" {
		t.Fatalf("groups: %+v", groups)
	}
	five, weekly := groups[0].Buckets[0], groups[0].Buckets[1]
	if five.ID != "gemini-5h" || !five.Disabled || five.WindowMins != 300 || five.RemainingPercent != 0 || five.ResetsAt != nil {
		t.Fatalf("disabled bucket: %+v", five)
	}
	if weekly.WindowMins != 10080 || weekly.RemainingPercent != 43.25 || weekly.ResetsAt == nil || weekly.ResetsAt.Format(time.RFC3339) != "2026-12-08T06:54:52Z" {
		t.Fatalf("weekly bucket: %+v", weekly)
	}
	if groups[1].Buckets[0].ResetsAt != nil || groups[2].Buckets[0].ResetsAt != nil || groups[2].Buckets[0].Window != "" || groups[2].Buckets[0].RemainingPercent != 50 {
		t.Fatalf("epoch/enterprise parsing: %+v", groups)
	}
	for _, invalid := range []string{
		strings.Replace(quotaFixture, `"SUCCESS"`, `"ERROR"`, 1),
		strings.Replace(quotaFixture, `"usage"`, `"help"`, 1),
		quotaFixture + `{}`,
	} {
		if parsed, ok := parseQuotaUsage([]byte(invalid)); ok || len(parsed) != 0 {
			t.Fatal("invalid usage accepted")
		}
	}
}

// agy omits the fraction when Google sent none, may omit a group's name, and
// lists only informational groups for plans without metered quota.
func TestParseQuotaUsageOptionalFields(t *testing.T) {
	usage := func(groups string) []byte {
		return []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[` + groups + `]}}}`)
	}
	for _, empty := range []string{``, `{"name":"Shared pool"}`, `{"name":"All Models","buckets":[{"id":"no-data"}]}`} {
		if groups, ok := parseQuotaUsage(usage(empty)); !ok || len(groups) != 0 {
			t.Fatalf("%q: %+v %v", empty, groups, ok)
		}
	}
	groups, ok := parseQuotaUsage(usage(`{"buckets":[{"id":"other","remaining_fraction":1}]},{"buckets":[{"id":"3p-5h","remaining_fraction":1}]},{"name":" ","buckets":[{"id":"gemini-5h","remaining_fraction":1}]}`))
	if !ok || len(groups) != 3 || groups[0].Name != "Gemini Models" || groups[1].Name != "Claude and GPT models" || groups[2].Name != "Antigravity" {
		t.Fatalf("unnamed groups: %+v", groups)
	}
}

func TestQuotaChildProcess(t *testing.T) {
	if len(os.Args) < 4 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "linked":
		app := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
		entries, err := os.ReadDir(app)
		if err != nil || len(entries) != 3 {
			os.Exit(1)
		}
		for _, entry := range entries {
			raw, err := os.ReadFile(filepath.Join(app, entry.Name()))
			if entry.Type() != os.ModeSymlink || err != nil || string(raw) != "sign-in "+entry.Name() {
				os.Exit(1)
			}
		}
		// What agy does after a token refresh: replace one name, drop the marker.
		if os.WriteFile(filepath.Join(app, "new"), []byte("refreshed"), 0600) != nil ||
			os.Rename(filepath.Join(app, "new"), filepath.Join(app, "antigravity-oauth-token")) != nil ||
			os.Remove(filepath.Join(app, "antigravity-oauth-token-unified-session")) != nil {
			os.Exit(1)
		}
		fallthrough
	case "ok":
		fmt.Fprintln(os.Stdout, quotaFixture)
		os.Exit(0)
	case "failure":
		fmt.Fprintln(os.Stderr, "private CLI diagnostic that must not be returned")
		fmt.Fprintln(os.Stdout, "private CLI output that must not be returned")
		os.Exit(1)
	case "unavailable":
		fmt.Fprintln(os.Stderr, "private detail: UNAVAILABLE (code 503)")
		os.Exit(1)
	case "deadline":
		fmt.Fprintln(os.Stdout, `{"status":"ERROR","message":"private detail: context deadline exceeded"}`)
		os.Exit(1)
	case "offline":
		fmt.Fprintln(os.Stderr, "Error: retrieving quota summary: private detail: dial tcp: lookup host: no such host")
		os.Exit(1)
	case "unmetered":
		fmt.Fprintln(os.Stdout, `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`)
		os.Exit(0)
	case "signed-out":
		fmt.Fprintln(os.Stderr, "please sign in")
		os.Exit(1)
	case "oversize":
		fmt.Fprint(os.Stdout, quotaFixture, strings.Repeat(" ", quotaStdoutMax))
		os.Exit(0)
	case "logout":
		dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
		for _, method := range []string{"initialize", "logout"} {
			var req wireMessage
			if dec.Decode(&req) != nil || req.Method != method {
				os.Exit(1)
			}
			result := json.RawMessage(`{}`)
			if method == "initialize" {
				result = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{"auth":{"logout":{}}}}`)
			}
			if enc.Encode(wireMessage{ID: req.ID, JSONRPC: "2.0", Result: result}) != nil {
				os.Exit(1)
			}
		}
		// Keep the pipe open until ACP shutdown.
		_ = dec.Decode(new(wireMessage))
		os.Exit(0)
	}
}

func quotaCommand(mode string) *exec.Cmd {
	return exec.Command(os.Args[0], "-test.run=^TestQuotaChildProcess$", "--", mode)
}

func quotaRuntime(t *testing.T, m *Manager, version string) {
	t.Helper()
	payload := []byte("managed fixture")
	path := filepath.Join(m.dir, "versions", version, m.executableName)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(installRecord{Version: version, Path: m.executableName, Bytes: int64(len(payload))})
	if err != nil || writeFileAtomic(filepath.Join(m.dir, "active.json"), raw) != nil {
		t.Fatal("could not write fake runtime record", err)
	}
}

func quotaAccount(t *testing.T, version string) (*Manager, *Manager, string) {
	t.Helper()
	m := NewManager(t.TempDir())
	useTestVault(m)
	quotaRuntime(t, m, version)
	a, err := m.CreateAccount("Quota fixture")
	if err != nil || m.SelectAccount(a.ID) != nil {
		t.Fatal("could not create/select fake account", err)
	}
	h, err := m.AccountForAction(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(h.dir, "test-home")
	if err := os.MkdirAll(filepath.Dir(h.dir), 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{h.dir, home, filepath.Join(home, "profile"), filepath.Join(home, "profile", acpAppDataDir)} {
		if err := safefile.EnsurePrivateDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range quotaSignInFiles {
		if err := safefile.CreatePrivateFile(filepath.Join(home, "profile", acpAppDataDir, name), []byte("sign-in "+name)); err != nil {
			t.Fatal(err)
		}
	}
	return m, h, home
}

func TestQuotaOldRuntimeNeverMountsOrRuns(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.5.21")
	m.pool.openVault = func(string) (string, func() error, error) { panic("unexpected mount") }
	m.testCommand = func(...string) *exec.Cmd { panic("unexpected command") }
	q, err := h.RefreshQuota(t.Context(), true)
	if err != nil || q.Status != "unsupported" || q.ReasonCode != "runtime_too_old" {
		t.Fatalf("quota: %+v %v", q, err)
	}
}

func TestQuotaSharedLeaseSingleFlightAndFailureKeepsSuccess(t *testing.T) {
	m, h, home := quotaAccount(t, "1.5.22")
	var mounts, launches atomic.Int32
	m.pool.openVault = func(string) (string, func() error, error) {
		mounts.Add(1)
		return home, func() error { return nil }, nil
	}
	var usageHome string
	m.pool.isolateUsage = func(cmd *exec.Cmd, leased, staged string) error {
		usageHome = staged
		path := filepath.Join(staged, ".gemini")
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) || leased != home || filepath.Dir(staged) != filepath.Join(home, "tmp") {
			return errors.New("credential staged before platform guard or in wrong directory")
		}
		cmd.Env = append(cmd.Env, "HOME="+staged)
		return nil
	}
	_, release, err := h.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	start, unblock := make(chan struct{}), make(chan struct{})
	m.testCommand = func(args ...string) *exec.Cmd {
		if !slices.Equal(args, []string{"usage", "--json"}) || launches.Add(1) != 1 {
			panic("wrong first quota invocation")
		}
		close(start)
		<-unblock
		return quotaCommand("linked")
	}
	results := make(chan QuotaSnapshot, 2)
	errs := make(chan error, 2)
	refresh := func() {
		q, err := h.RefreshQuota(t.Context(), true)
		results <- q
		errs <- err
	}
	go refresh()
	<-start
	go refresh()
	joined := waitQuotaState(t.Context(), m, func() bool { return h.quotaFlight != nil && h.quotaFlight.waiters == 2 })
	close(unblock)
	if !joined {
		t.Fatal("concurrent probe did not join the first flight")
	}
	q := <-results
	if q.Status != "ok" || (<-results).CheckedAt != q.CheckedAt || <-errs != nil || <-errs != nil || mounts.Load() != 1 || launches.Load() != 1 {
		t.Fatalf("shared probe failed: %+v", q)
	}
	if _, err := os.Lstat(usageHome); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("usage home not retired: %v", err)
	}
	for _, name := range quotaSignInFiles {
		if raw, err := os.ReadFile(filepath.Join(home, "profile", acpAppDataDir, name)); err != nil || string(raw) != "sign-in "+name {
			t.Fatalf("the quota check changed the account's sign-in: %q %v", raw, err)
		}
	}
	accounts, _, err := m.AccountSummaries()
	if err != nil || len(accounts) != 2 || accounts[0].Quota != nil || accounts[1].Quota == nil || h.Status().Quota == nil {
		t.Fatalf("missing or cross-account cache: %v", err)
	}
	if cached, err := h.RefreshQuota(t.Context(), true); err != nil || cached.CheckedAt != q.CheckedAt {
		t.Fatalf("forced refresh bypassed debounce: %+v %v", cached, err)
	}
	m.pool.mu.Lock()
	q.LastAttemptAt = time.Now().Add(-time.Minute).UTC()
	err = h.writeQuotaLocked(q)
	m.pool.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if cached, err := h.RefreshQuota(t.Context(), false); err != nil || cached.LastAttemptAt != q.LastAttemptAt {
		t.Fatalf("non-forced refresh bypassed 5 min interval: %+v %v", cached, err)
	}
	m.testCommand = func(...string) *exec.Cmd { return quotaCommand("oversize") }
	stale, err := h.RefreshQuota(t.Context(), true)
	if err != nil || stale.Status != "ok" || stale.CheckedAt != q.CheckedAt || stale.LastError == nil || stale.LastError.ReasonCode != "unexpected_output" || !stale.LastAttemptAt.After(q.LastAttemptAt) {
		t.Fatalf("failed probe replaced previous data: %+v %v", stale, err)
	}
	restarted := NewManager(filepath.Dir(m.dir))
	restarted.hostOS = "darwin"
	if view := restarted.Status().Quota; view == nil || view.LastError == nil || view.CheckedAt != q.CheckedAt {
		t.Fatalf("last successful quota was not persisted: %+v", view)
	}

	release()
	m.pool.openVault = func(string) (string, func() error, error) {
		return "", nil, errors.New("native mount diagnostic")
	}
	m.testCommand = func(...string) *exec.Cmd { panic("quota launched without a mount") }
	m.pool.mu.Lock()
	stale.LastAttemptAt = time.Now().Add(-10 * time.Minute).UTC()
	err = h.writeQuotaLocked(stale)
	m.pool.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	failedMount, err := h.RefreshQuota(t.Context(), false)
	if err != nil || failedMount.CheckedAt != q.CheckedAt || failedMount.LastError == nil || failedMount.LastError.Message != quotaFailed.Message || !failedMount.LastAttemptAt.After(stale.LastAttemptAt) {
		t.Fatalf("mount failure did not safely retain previous data: %+v %v", failedMount, err)
	}
}

func waitQuotaState(ctx context.Context, m *Manager, reached func() bool) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		m.pool.mu.Lock()
		ok := reached()
		m.pool.mu.Unlock()
		if ok {
			return true
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return false
		}
	}
}

func TestQuotaConsentRevocationCancelsAndClears(t *testing.T) {
	m := NewManager(t.TempDir())
	m.hostOS = "windows"
	quotaRuntime(t, m, "1.5.25")
	m.testIsolation = func() IsolationStatus { return isolationReady }
	m.testCommand = func(...string) *exec.Cmd { panic("quota launched without consent") }
	if _, err := m.RefreshQuota(t.Context(), true); !errors.Is(err, ErrLocalAccountConsent) {
		t.Fatalf("missing consent gate: %v", err)
	}
	if err := m.SetLocalAccountConsent(true); err != nil {
		t.Fatal(err)
	}
	h, err := m.AccountForAction(localAccount)
	if err != nil {
		t.Fatal(err)
	}
	m.testCommand = func(...string) *exec.Cmd {
		cmd := quotaCommand("failure")
		cmd.Env = append(os.Environ(), "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1")
		return cmd
	}
	quota, err := h.RefreshQuota(t.Context(), true)
	if err != nil || quota.ReasonCode != "probe_failed" || strings.Contains(quota.Message, "private CLI") || quota.Status != "error" {
		t.Fatalf("unexpected failure classification: %+v %v", quota, err)
	}
	m.pool.mu.Lock()
	quota.LastAttemptAt = time.Now().Add(-time.Hour).UTC()
	err = h.writeQuotaLocked(quota)
	m.pool.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	start, unblock := make(chan struct{}), make(chan struct{})
	m.testCommand = func(...string) *exec.Cmd {
		close(start)
		<-unblock
		return quotaCommand("ok")
	}
	result := make(chan error, 1)
	go func() { _, err := h.RefreshQuota(t.Context(), true); result <- err }()
	<-start
	revoked := make(chan error, 1)
	go func() { revoked <- m.SetLocalAccountConsent(false) }()
	changing := waitQuotaState(t.Context(), m, func() bool { return h.quotaChanging })
	close(unblock)
	if !changing || !errors.Is(<-result, context.Canceled) {
		t.Fatal("revocation did not cancel the flight")
	}
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(h.quotaPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revocation left cache: %v", err)
	}
	accounts, _, err := m.AccountSummaries()
	if err != nil || accounts[0].Quota != nil || h.Status().Quota != nil {
		t.Fatal("revoked account still exposes quota")
	}
}

func TestQuotaRejectsLinkedCredential(t *testing.T) {
	m, h, home := quotaAccount(t, "1.5.22")
	token := filepath.Join(home, "profile", acpAppDataDir, quotaSignInFiles[0])
	if err := os.Rename(token, token+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(token+".real", token); err != nil {
		t.Skipf("host cannot create a test symlink: %v", err)
	}
	m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
	m.testCommand = func(...string) *exec.Cmd { return quotaCommand("ok") }
	m.testQuotaProcess = func(*exec.Cmd) (quotaProcess, error) { panic("a linked sign-in must never be used") }
	q, err := h.RefreshQuota(t.Context(), true)
	if err != nil || q.ReasonCode != "probe_failed" {
		t.Fatalf("linked credential accepted or leaked: %+v %v", q, err)
	}
}

func TestNativeQuotaNeverLaunchesWithLegacyManagedCredentials(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.5.27")
	m.hostOS = "windows" // macOS links the older sign-in instead
	m.testCommand = func(...string) *exec.Cmd {
		panic("native-only quota must not launch for a legacy managed login")
	}
	for _, target := range []*Manager{m, h} {
		s, err := target.RefreshNativeQuota(t.Context(), true)
		if err != nil || s.ReasonCode != "native_profile_required" || len(s.Groups) != 0 {
			t.Fatalf("native quota: %+v %v", s, err)
		}
	}
}

func TestQuotaTransientFailureRetriesWithinFlight(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.6.3")
	m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
	var calls atomic.Int32
	m.testCommand = func(...string) *exec.Cmd {
		if calls.Add(1) == 1 {
			return quotaCommand("unavailable")
		}
		return quotaCommand("ok")
	}
	q, err := h.RefreshQuota(t.Context(), true)
	if err != nil || q.Status != "ok" || q.LastError != nil || calls.Load() != 2 {
		t.Fatalf("unexpected recovery: %+v %v calls=%d", q, err, calls.Load())
	}
}

func TestQuotaTimeoutDoesNotRelaunchOrTrapManualRefresh(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.6.3")
	cached := seedQuotaCache(t, h)
	m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
	var calls atomic.Int32
	m.testCommand = func(...string) *exec.Cmd {
		if calls.Add(1) == 1 {
			return quotaCommand("deadline")
		}
		return quotaCommand("ok")
	}
	_, release, err := h.leaseAccountForRuntime(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	q, err := h.RefreshQuota(t.Context(), true)
	if err != nil || calls.Load() != 1 || q.LastError == nil || q.LastError.ReasonCode != "timeout" || !q.CheckedAt.Equal(cached.CheckedAt) {
		t.Fatalf("timeout should return the previous data after one check: %+v %v calls=%d", q, err, calls.Load())
	}
	if _, err = h.RefreshQuota(t.Context(), true); err != nil || calls.Load() != 1 {
		t.Fatalf("immediate duplicate was not debounced: %v", err)
	}
	q.LastAttemptAt = time.Now().UTC().Add(-5 * time.Second)
	m.pool.mu.Lock()
	err = h.writeQuotaLocked(q)
	m.pool.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.RefreshQuota(t.Context(), false); err != nil || calls.Load() != 1 {
		t.Fatalf("passive refresh unexpectedly ran: %v", err)
	}
	q, err = h.RefreshQuota(t.Context(), true)
	if err != nil || calls.Load() != 2 || q.Status != "ok" || q.LastError != nil || !q.CheckedAt.After(cached.CheckedAt) {
		t.Fatalf("manual retry still showing stale data: %+v %v calls=%d", q, err, calls.Load())
	}
}

func TestQuotaFailureReasons(t *testing.T) {
	for mode, want := range map[string]string{"unavailable": "network", "deadline": "timeout", "offline": "network", "unmetered": "no_metered_quota", "oversize": "unexpected_output", "signed-out": "not_signed_in", "failure": "probe_failed"} {
		m, h, _ := quotaAccount(t, "1.6.3")
		m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
		m.testCommand = func(...string) *exec.Cmd { return quotaCommand(mode) }
		q, err := h.RefreshQuota(t.Context(), true)
		if err != nil || q.ReasonCode != want || strings.Contains(q.Message, "private") {
			t.Errorf("%s: %+v %v", mode, q, err)
		}
	}
}

func TestQuotaKeepsUnifiedSignInChoice(t *testing.T) {
	env := quotaEnv([]string{"AGY_UNIFIED_LOGIN=0", "AGY_OTHER=1", "XDG_DATA_HOME=/x"}, "/tmp/x", true)
	if !slices.Contains(env, "AGY_UNIFIED_LOGIN=0") || slices.Contains(env, "AGY_OTHER=1") || slices.Contains(env, "XDG_DATA_HOME=/x") {
		t.Fatalf("quota environment: %v", env)
	}
}

func TestQuotaLateResultRejectedAfterAccountSwitch(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.5.27")
	b, err := m.CreateAccount("B")
	if err != nil {
		t.Fatal(err)
	}
	m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
	started, finish := make(chan struct{}), make(chan struct{})
	m.testCommand = func(...string) *exec.Cmd { close(started); <-finish; return quotaCommand("ok") }
	result := make(chan error, 1)
	go func() { _, err := h.RefreshNativeQuota(t.Context(), true); result <- err }()
	select {
	case <-started:
	case err := <-result:
		t.Fatalf("probe not started: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("probe startup timed out")
	}
	err = m.SelectAccount(b.ID)
	close(finish)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, errAccountChanged) {
		t.Fatalf("late quota returned: %v", err)
	}
	if h.Status().Quota != nil || m.Status().Quota != nil {
		t.Fatal("late quota was persisted")
	}
	if _, _, err = h.leaseAccountForRuntime(t.Context(), false); !errors.Is(err, errAccountChanged) {
		t.Fatal("stale model launch retargeted")
	}
}

func TestQuotaSignOutDropsPreviousSuccess(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.5.27")
	seedQuotaCache(t, h)
	m.pool.isolateUsage = func(*exec.Cmd, string, string) error { return nil }
	m.testCommand = func(...string) *exec.Cmd { return quotaCommand("signed-out") }
	q, err := h.RefreshNativeQuota(t.Context(), true)
	if err != nil || q.ReasonCode != "not_signed_in" || len(q.Groups) != 0 {
		t.Fatalf("previous identity quota returned: %+v %v", q, err)
	}
	if cached := h.Status().Quota; cached == nil || len(cached.Groups) != 0 || cached.ReasonCode != "not_signed_in" {
		t.Fatal("old cache still visible")
	}
}

func TestAccountProbeCacheRejectsMalformedAndLinkedIdentity(t *testing.T) {
	m, h, _ := quotaAccount(t, "1.5.27")
	path := filepath.Join(h.dir, "probe.json")
	if err := writeFileAtomic(path, []byte(`{"signed_in":true,"models":"bad"}`)); err != nil {
		t.Fatal(err)
	}
	if m.AccountReady() || h.readProbe().SignedIn != nil {
		t.Fatal("partial probe accepted")
	}
	other := filepath.Join(t.TempDir(), "other.json")
	if err := writeFileAtomic(other, []byte(`{"signed_in":true,"account":"other"}`)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Skip("symlinks unavailable")
	}
	if m.AccountReady() || h.readProbe().Account != "" {
		t.Fatal("sibling identity accepted")
	}
}
