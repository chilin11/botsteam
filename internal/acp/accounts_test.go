package acp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// These platform-neutral pool tests model the existing macOS vault contract.
// Windows policy and real Windows filesystem leases have separate fixtures.
func useTestVault(m *Manager) {
	m.pool.legacyLayoutFixture = true
	m.hostOS = "darwin"
	m.pool.openVault = func(dir string) (string, func() error, error) {
		home := filepath.Join(dir, "test-home")
		return home, func() error { return nil }, os.MkdirAll(home, 0700)
	}
	m.pool.isolate = func(cmd *exec.Cmd, home string) error { cmd.Env = append(cmd.Env, "HOME="+home); return nil }
}
func TestAccountPoolSwitchResumeAndRestart(t *testing.T) {
	m, cfg, _, log := fakeManager(t, true)
	cfg.SessionDir = filepath.Join(cfg.SessionDir, "private-history")
	useTestVault(m)
	a, e := m.CreateAccount("Work")
	if e != nil {
		t.Fatal(e)
	}
	b, e := m.CreateAccount("Personal")
	if e != nil {
		t.Fatal(e)
	}
	for i, id := range []string{localAccount, a.ID, b.ID, a.ID, localAccount} {
		if err := m.SelectAccount(id); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(log + ".session_resume")
		if _, err, _ := runTurn(t, cfg, "hello"); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(log + ".session_resume")
		if (err == nil) != (i >= 3) {
			t.Fatalf("turn %d unexpectedly resumed / did not resume", i)
		}
	}
	if err := m.SelectAccount(b.ID); err != nil {
		t.Fatal(err)
	}
	restarted := NewManager(filepath.Dir(m.dir))
	l, id, e := restarted.Accounts()
	if e != nil || id != b.ID || len(l) != 3 {
		t.Fatalf("lost selection: %v %s %v", l, id, e)
	}
}
func TestAccountPoolFenceAndFailClosed(t *testing.T) {
	m := NewManager(t.TempDir())
	useTestVault(m)
	a, _ := m.CreateAccount("Work")
	h, e := m.AccountForAction("")
	if e != nil {
		t.Fatal(e)
	}
	if e = m.SelectAccount(a.ID); e != nil {
		t.Fatal(e)
	}
	if _, _, e = h.accountLease(); !errors.Is(e, errAccountChanged) {
		t.Fatal("stale local action retargeted", e)
	}
	if _, e = m.AccountForAction(""); e == nil {
		t.Fatal("legacy request selected a managed account")
	}
	sc, rel, e := m.accountLease()
	if e != nil {
		t.Fatal(e)
	}
	if sc.accountID != a.ID || m.SelectAccount(localAccount) != ErrBusy {
		t.Fatal("selection drift during run")
	}
	rel()
	if e = m.MarkSuspended("test suspended"); e != nil {
		t.Fatal(e)
	}
	if e = m.SelectAccount(localAccount); e != nil {
		t.Fatal(e)
	}
	if _, _, e = m.accountLease(); !errors.Is(e, ErrSuspended) {
		t.Fatal("global suspension bypassed", e)
	}
	if e = m.ClearSuspension(); e != nil {
		t.Fatal(e)
	}
	if e = m.SelectAccount(a.ID); e != nil {
		t.Fatal(e)
	}
	m.pool.openVault = func(string) (string, func() error, error) { return "", nil, errors.New("locked") }
	if _, _, e = m.accountLease(); e == nil || m.accountBusy() {
		t.Fatal("vault failure should not run or leak slot")
	}
	m.pool.openVault = func(string) (string, func() error, error) {
		return t.TempDir(), func() error { return errors.New("cannot detach") }, nil
	}
	_, rel, e = m.accountLease()
	if e != nil {
		t.Fatal(e)
	}
	rel()
	if e = m.SelectAccount(localAccount); e == nil {
		t.Fatal("switched after unconfirmed detach")
	}
	if _, _, e = m.accountLease(); e == nil {
		t.Fatal("started after unconfirmed detach")
	}
}
func TestAccountPoolInvalidRegistry(t *testing.T) {
	m := NewManager(t.TempDir())
	useTestVault(m)
	a, e := m.CreateAccount("One")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.CreateAccount("One"); e == nil {
		t.Fatal("duplicate allowed")
	}
	if e = m.SelectAccount("../bad"); e == nil {
		t.Fatal("path accepted")
	}
	h, _ := m.AccountForAction(localAccount)
	h.writeProbe(probeCache{Account: "local-only@example.invalid"})
	if e = m.SelectAccount(a.ID); e != nil {
		t.Fatal(e)
	}
	h, _ = m.AccountForAction(a.ID)
	if h.readProbe().Account != "" {
		t.Fatal("cached other account")
	}
	if err := os.WriteFile(filepath.Join(m.dir, "accounts.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, e = m.accountLease(); e == nil {
		t.Fatal("invalid registry silently chose local")
	}
}
func TestScopedOneTimeLoginCode(t *testing.T) {
	m := NewManager(t.TempDir())
	var got []string
	m.login = &TaskState{State: "running", Phase: "code", Flow: "once"}
	m.submit = func(s string) error { got = append(got, s); return nil }
	for _, bad := range []string{"x\ny", strings.Repeat("a", 2050), "https://accounts.google.com/test"} {
		if m.SubmitLoginCode("once", bad) == nil {
			t.Fatal("invalid response accepted")
		}
	}
	if m.SubmitLoginCode("prior", "synthetic") == nil {
		t.Fatal("accepted stale flow")
	}
	if e := m.SubmitLoginCode("once", "4/test-synthetic"); e != nil {
		t.Fatal(e)
	}
	if m.SubmitLoginCode("once", "again") == nil || !reflect.DeepEqual(got, []string{"4/test-synthetic"}) {
		t.Fatal("code replayed")
	}
}

func TestLoginCodeChild(t *testing.T) {
	if os.Getenv("ACP_TEST_LOGIN_CHILD") != "1" {
		return
	}
	os.Stdout.WriteString("https://accounts.google.com/o/oauth2/auth?redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback\n")
	var b [64]byte
	n, _ := os.Stdin.Read(b[:])
	if string(b[:n]) != "synthetic-code\n" {
		os.Exit(2)
	}
	os.Exit(0)
}
func TestManagedLoginUsesSameAccountUntilProbe(t *testing.T) {
	m, _, _, _ := fakeManager(t, true)
	useTestVault(m)
	old := m.testCommand
	m.testCommand = func(args ...string) *exec.Cmd {
		if len(args) == 1 && args[0] == "--login" {
			c := exec.Command(os.Args[0], "-test.run=^TestLoginCodeChild$")
			c.Env = append(os.Environ(), "ACP_TEST_LOGIN_CHILD=1")
			return c
		}
		return old(args...)
	}
	a, e := m.CreateAccount("managed")
	if e != nil {
		t.Fatal(e)
	}
	if e = m.SelectAccount(a.ID); e != nil {
		t.Fatal(e)
	}
	h, _ := m.AccountForAction(a.ID)
	if e = h.StartLogin(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.CancelLogin)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for {
		s := h.Status()
		if s.Login != nil && s.Login.Phase == "code" {
			if m.SelectAccount(localAccount) != ErrBusy {
				t.Fatal("switch during login")
			}
			if e = h.SubmitLoginCode(s.Login.Flow, "synthetic-code"); e != nil {
				t.Fatal(e)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal("login prompt missing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for h.Status().Running {
		if ctx.Err() != nil {
			t.Fatal("login stuck")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.readProbe().SignedIn == nil || !*h.readProbe().SignedIn {
		t.Fatal("post-login probe missing")
	}
	l, active, e := m.Accounts()
	if len(l) != 2 || active != a.ID || e != nil {
		t.Fatal("changed active account")
	}
}

func TestIsolatedOnlyPoolNewDeleteAndNoSharedLogin(t *testing.T) {
	m, cfg, _, _ := fakeManager(t, true)
	useTestVault(m)
	var removed []string
	m.pool.removeVault = func(dir string) error { removed = append(removed, dir); return os.RemoveAll(dir) }
	m.RequireIsolatedAccounts()
	// The shared IDE sign-in is hidden, reports no account and never runs.
	if s := m.Status(); !s.NeedsAccount || (s.SignedIn != nil && *s.SignedIn) || len(s.Models) != 0 || s.Account != "" {
		t.Fatalf("shared login leaked into status: %+v", s)
	}
	if _, err, _ := runTurn(t, cfg, "hello"); !errors.Is(err, ErrNoAccount) && (err == nil || !strings.Contains(err.Error(), ErrNoAccount.Error())) {
		t.Fatalf("shared login ran: %v", err)
	}
	if _, err := m.Refresh(context.Background()); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("shared refresh: %v", err)
	}
	if l, active, _ := m.AccountSummaries(); len(l) != 0 || active != localAccount {
		t.Fatalf("local row exposed: %+v", l)
	}
	// Unlabelled accounts get unique placeholder names.
	a, e := m.CreateAccount("")
	b, e2 := m.CreateAccount("")
	if e != nil || e2 != nil || a.Name == b.Name || a.Name == "" {
		t.Fatalf("auto names: %+v %+v %v %v", a, b, e, e2)
	}
	if err := m.SelectAccount(b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err, _ := runTurn(t, cfg, "hello"); err != nil {
		t.Fatal(err)
	}
	// Busy: never delete while a session/sign-in holds the lane.
	release, err := m.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteAccount(a.ID); !errors.Is(err, ErrBusy) {
		t.Fatalf("deleted while busy: %v", err)
	}
	release()
	if m.DeleteAccount(localAccount) == nil || m.DeleteAccount("a-"+strings.Repeat("0", 32)) == nil {
		t.Fatal("deleted local or unknown account")
	}
	// Deleting the active account removes its vault and selects another isolated one.
	if err := m.DeleteAccount(b.ID); err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0] != filepath.Join(m.dir, "accounts", b.ID) {
		t.Fatalf("vault not removed: %v", removed)
	}
	if l, active, _ := m.AccountSummaries(); len(l) != 1 || l[0].ID != a.ID || active != a.ID {
		t.Fatalf("after delete: %+v %s", l, active)
	}
	if err := m.DeleteAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, active, _ := m.AccountSummaries(); active != localAccount || !m.Status().NeedsAccount {
		t.Fatal("deleting the last account must require a new one")
	}
}

func TestNewAccountAndLoginRollsBackWhenSignInCannotStart(t *testing.T) {
	m := NewManager(t.TempDir()) // not installed: sign-in cannot start
	m.hostOS = "darwin"
	vaultOpened := 0
	m.pool.openVault = func(string) (string, func() error, error) {
		vaultOpened++
		return "", nil, errors.New("unexpected vault open")
	}
	m.pool.removeVault = os.RemoveAll
	m.RequireIsolatedAccounts()
	keep, _ := m.CreateAccount("Keep")
	if err := m.SelectAccount(keep.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.StartLogin(); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("StartLogin without runtime: got %v, want ErrNotInstalled", err)
	}
	if err := m.NewAccountAndLogin(); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("NewAccountAndLogin without runtime: got %v, want ErrNotInstalled", err)
	}
	if vaultOpened != 0 {
		t.Fatalf("missing runtime still opened account vault %d times", vaultOpened)
	}
	if l, active, _ := m.AccountSummaries(); len(l) != 1 || l[0].ID != keep.ID || active != keep.ID {
		t.Fatalf("missing runtime left %+v active %s", l, active)
	}

	// Blocked storage must fail fast without leaking an undeletable account.
	m.testCommand = func(args ...string) *exec.Cmd { return exec.Command("/nonexistent-acp") }
	m.pool.storageErr = errors.New("vault stuck")
	if err := m.NewAccountAndLogin(); err == nil || err.Error() != "vault stuck" {
		t.Fatalf("storageErr did not block NewAccountAndLogin: %v", err)
	}
	if l, active, _ := m.AccountSummaries(); len(l) != 1 || l[0].ID != keep.ID || active != keep.ID {
		t.Fatalf("storageErr leaked %+v active %s", l, active)
	}
	m.pool.storageErr = nil

	// Vault/launch failure after account creation rolls back cleanly.
	if err := m.NewAccountAndLogin(); err == nil {
		t.Fatal("sign-in started with failing vault")
	}
	if vaultOpened != 1 {
		t.Fatalf("expected one vault open attempt, got %d", vaultOpened)
	}
	if l, active, _ := m.AccountSummaries(); len(l) != 1 || l[0].ID != keep.ID || active != keep.ID {
		t.Fatalf("rollback left %+v active %s", l, active)
	}
}

func TestRotateAfterLimitMovesToNextSignedInAccount(t *testing.T) {
	m := NewManager(t.TempDir())
	useTestVault(m)
	m.RequireIsolatedAccounts()
	var ids []string
	for _, n := range []string{"A", "B", "C", "D"} {
		a, err := m.CreateAccount(n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	signed := func(id, email string) {
		r := m.root()
		r.pool.mu.Lock()
		h := r.handleLocked(id)
		r.pool.mu.Unlock()
		yes := true
		h.writeProbe(probeCache{SignedIn: &yes, Account: email, CheckedAt: time.Now()})
	}
	signed(ids[0], "a@x")
	signed(ids[2], "c@x") // B is not signed in
	signed(ids[3], "d@x")
	if err := m.SelectAccount(ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RotateAfterLimit("", "", nil); err == nil {
		t.Fatal("rotated while switching is off")
	}
	if err := m.SetAutoRotate(true); err != nil {
		t.Fatal(err)
	}
	release, _ := m.Acquire()
	if _, err := m.RotateAfterLimit("", "", nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("rotated while busy: %v", err)
	}
	release()
	// A stops: skip unsigned B, C becomes the account in use and stays.
	r, err := m.RotateAfterLimit("", "", nil)
	if err != nil || r.FromID != ids[0] || r.ToID != ids[2] || r.From != "a@x" || r.To != "c@x" {
		t.Fatalf("first rotation: %+v %v", r, err)
	}
	if _, active, _ := m.AccountSummaries(); active != ids[2] {
		t.Fatal("C must stay in use")
	}
	// Later task: C stops -> D; D stops -> wraps to A (no cooldown kept).
	if r, err = m.RotateAfterLimit("", "", nil); err != nil || r.To != "d@x" {
		t.Fatalf("second rotation: %+v %v", r, err)
	}
	if r, err = m.RotateAfterLimit("", "", nil); err != nil || r.To != "a@x" {
		t.Fatalf("wrap-around: %+v %v", r, err)
	}
	// Within one task, accounts it already left are not retried.
	if _, err = m.RotateAfterLimit("", "", []string{ids[2], ids[3]}); err == nil {
		t.Fatal("retried an account this task already left")
	}
	if _, active, _ := m.AccountSummaries(); active != ids[0] {
		t.Fatal("a refused rotation must keep the current account")
	}
	m.pool.mu.Lock()
	c := m.handleLocked(ids[2])
	m.pool.mu.Unlock()
	c.noteLimit(classify("Your AI credits balance is too low to continue. Resets in 5m.", false))
	c.noteLimit(classify("quota_exhausted", false))
	if r, err = m.RotateAfterLimit("", "", nil); err != nil || r.ToID != ids[3] {
		t.Fatalf("didn't skip cooling account: %+v %v", r, err)
	}
	m.pool.mu.Lock()
	c.rotationAfter = time.Now().Add(-time.Second)
	m.pool.mu.Unlock()
	if r, err = m.RotateAfterLimit("", "", []string{ids[0]}); err != nil || r.ToID != ids[2] {
		t.Fatalf("expired cooldown blocked account: %+v %v", r, err)
	}
}

// Concurrent sessions on one account: a shared Run lease does not block the
// switch, and a second session stopping on the same old account follows the
// first switch instead of advancing past it.
func TestRotationFollowsConcurrentSwitch(t *testing.T) {
	m := NewManager(t.TempDir())
	m.hostOS = "darwin"
	m.pool.openVault = func(string) (string, func() error, error) { return t.TempDir(), func() error { return nil }, nil }
	var ids []string
	for _, n := range []string{"A", "B", "C"} {
		a, err := m.CreateAccount(n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
		r := m.root()
		r.pool.mu.Lock()
		h := r.handleLocked(a.ID)
		r.pool.mu.Unlock()
		yes := true
		h.writeProbe(probeCache{SignedIn: &yes, Account: strings.ToLower(n) + "@x", CheckedAt: time.Now()})
	}
	if err := m.SelectAccount(ids[0]); err != nil || m.SetAutoRotate(true) != nil {
		t.Fatal(err)
	}
	_, running, err := m.leaseAccount(t.Context(), false) // a third Run still on A
	if err != nil {
		t.Fatal(err)
	}
	defer running()
	m.noteSessionAccount(sessionKey("d", "one"), ids[0])
	m.noteSessionAccount(sessionKey("d", "two"), ids[0])
	first, err := m.RotateAfterLimit("d", "one", nil)
	if err != nil || first.FromID != ids[0] || first.ToID != ids[1] {
		t.Fatalf("first: %+v %v", first, err)
	}
	second, err := m.RotateAfterLimit("d", "two", nil)
	if err != nil || second.FromID != ids[0] || second.ToID != ids[1] || second.To != "b@x" {
		t.Fatalf("second session must follow to B, not advance: %+v %v", second, err)
	}
	if _, err := m.RotateAfterLimit("", "unrecorded-run", nil); !errors.Is(err, errNoRotation) {
		t.Fatalf("missing run receipt must not rotate the current account: %v", err)
	}
	if _, active, _ := m.AccountSummaries(); active != ids[1] {
		t.Fatal("selection advanced twice")
	}
	// A task that already left B advances from its own account instead.
	m.noteSessionAccount(sessionKey("d", "three"), ids[0])
	third, err := m.RotateAfterLimit("d", "three", []string{ids[1]})
	if err != nil || third.ToID != ids[2] {
		t.Fatalf("third: %+v %v", third, err)
	}
}

func TestAccountReadyUsesOnlyTheLastCheck(t *testing.T) {
	m := NewManager(t.TempDir())
	if m.host() == "windows" {
		if err := m.SetLocalAccountConsent(true); err != nil {
			t.Fatal(err)
		}
	}
	if m.AccountReady() {
		t.Fatal("ready before any check")
	}
	yes := true
	h, err := m.activeHandle("", false)
	if err != nil {
		t.Fatal(err)
	}
	h.writeProbe(probeCache{SignedIn: &yes, Account: "a@x", CheckedAt: time.Now()})
	if !m.AccountReady() {
		t.Fatal("signed-in account not ready")
	}
	h.writeProbe(probeCache{SignedIn: &yes, Account: "a@x", Error: "check failed", CheckedAt: time.Now()})
	if m.AccountReady() {
		t.Fatal("check error ignored")
	}
	h.writeProbe(probeCache{SignedIn: &yes, Account: "a@x", CheckedAt: time.Now()})
	if err := m.MarkSuspended("test"); err != nil || m.AccountReady() {
		t.Fatal("suspension ignored", err)
	}
	if err := m.ClearSuspension(); err != nil || !m.AccountReady() {
		t.Fatal("clear did not restore readiness", err)
	}
	m.pool.storageErr = errors.New("detach failed")
	if m.AccountReady() {
		t.Fatal("storage error ignored")
	}
	m.pool.storageErr = nil
	if !m.AccountReady() {
		t.Fatal("clearing storage error did not restore readiness")
	}
	m.RequireIsolatedAccounts()
	if m.AccountReady() {
		t.Fatal("shared IDE sign-in reported ready in isolated-only mode")
	}
}
