package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"botsteam/internal/safefile"
)

func TestWindowsLocalAccountConsentAndIsolationGuard(t *testing.T) {
	data := t.TempDir()
	m := NewManager(data)
	m.hostOS = "windows"
	signed := true
	m.writeProbe(probeCache{Account: "old-fixture", SignedIn: &signed, CheckedAt: time.Now()})
	if m.AccountReady() || !m.Status().NeedsAccount || !errors.Is(m.StartLogin(), ErrLocalAccountConsent) ||
		!errors.Is(m.LocalAdmission(), ErrLocalAccountConsent) || !errors.Is(m.SelectAccount(localAccount), ErrLocalAccountConsent) {
		t.Fatal("old probe bypassed consent")
	}
	if accounts, _, err := m.AccountSummaries(); err != nil || accounts[0].Email != "" || accounts[0].SignedIn != nil {
		t.Fatalf("leaked pre-consent probe: %+v %v", accounts, err)
	}
	if _, err := m.CreateAccount("fixture"); !errors.Is(err, ErrIsolationUnverified) {
		t.Fatalf("create without proof: %v", err)
	}
	if err := m.SetLocalAccountConsent(true); err != nil {
		t.Fatal(err)
	}
	if m.AccountReady() || m.readProbe().SignedIn != nil {
		t.Fatal("pre-consent probe survived")
	}
	restart := NewManager(data)
	restart.hostOS = "windows"
	if err := restart.LocalAdmission(); err != nil {
		t.Fatal("consent did not survive restart", err)
	}
	account, release, err := restart.bindAccount(false)
	if err != nil || account.managed() {
		t.Fatal("bound non-default account", err)
	}
	if !errors.Is(restart.SetLocalAccountConsent(false), ErrBusy) {
		t.Fatal("revoked while Run acquired account")
	}
	release()
	for _, err := range []error{restart.DeleteAccount(localAccount), account.Logout(context.Background())} {
		if err == nil {
			t.Fatal("allowed destructive action on shared login")
		}
	}
	if err = restart.SetLocalAccountConsent(false); err != nil || !errors.Is(m.LocalAdmission(), ErrLocalAccountConsent) {
		t.Fatal("revoked consent remained active", err)
	}
}

func TestWindowsRotationNeverUsesLocalAccount(t *testing.T) {
	m := NewManager(t.TempDir())
	useTestVault(m)
	m.hostOS = "windows"
	isolation := isolationReady
	m.testIsolation = func() IsolationStatus { return isolation }
	a, err := m.CreateAccount("Account A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.CreateAccount("Account B")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SelectAccount(a.ID); err != nil || m.LocalAdmission() != nil {
		t.Fatal("isolated account incorrectly required consent", err)
	}
	if err := m.SetLocalAccountConsent(true); err != nil {
		t.Fatal(err)
	}
	yes := true
	for _, id := range []string{localAccount, a.ID, b.ID} {
		m.pool.mu.Lock()
		h := m.handleLocked(id)
		m.pool.mu.Unlock()
		if h.managed() {
			if err := os.MkdirAll(filepath.Dir(h.dir), 0700); err != nil {
				t.Fatal(err)
			}
			if err := safefile.EnsurePrivateDir(h.dir); err != nil {
				t.Fatal(err)
			}
		}
		h.writeProbe(probeCache{SignedIn: &yes, Account: id + "@fixture.invalid", CheckedAt: time.Now()})
	}
	if err := m.SetAutoRotate(true); err != nil {
		t.Fatal(err)
	}
	if err := m.SelectAccount(localAccount); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RotateAfterLimit("", "", nil); !errors.Is(err, errNoRotation) {
		t.Fatalf("rotated away from local: %v", err)
	}
	m.noteSessionAccount(sessionKey("d", "limited"), a.ID)
	if r, err := m.RotateAfterLimit("d", "limited", nil); err != nil || r.ToID != b.ID {
		t.Fatalf("rotation selected local or missed B: %+v %v", r, err)
	}
	if err := m.SetLocalAccountConsent(false); err != nil {
		t.Fatal(err)
	}
	if _, id, _ := m.Accounts(); id != b.ID || m.LocalAdmission() != nil {
		t.Fatal("consent revocation changed independent selection or readiness")
	}
	isolation = isolationFailed
	for _, err := range []error{m.SelectAccount(a.ID), m.LocalAdmission(), m.StartLogin(), m.Logout(t.Context()), m.NewAccountAndLogin()} {
		if !errors.Is(err, ErrIsolationUnverified) {
			t.Fatalf("unapproved independent admission: %v", err)
		}
	}
	if _, err := m.Refresh(t.Context()); !errors.Is(err, ErrIsolationUnverified) {
		t.Fatalf("unapproved refresh: %v", err)
	}
	if _, err := m.RotateAfterLimit("", "", nil); !errors.Is(err, errNoRotation) {
		t.Fatalf("rotated without an approved image: %v", err)
	}
	if err := m.SetLocalAccountConsent(true); err != nil {
		t.Fatal(err)
	}
	if err := m.SelectAccount(localAccount); err != nil || m.LocalAdmission() != nil {
		t.Fatal("independent failure affected consented local", err)
	}
}

func TestWindowsHeadlessResolutionAndSandbox(t *testing.T) {
	root := t.TempDir()
	edge := filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe")
	if err := os.MkdirAll(filepath.Dir(edge), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(edge, []byte("non-executed fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"LOCALAPPDATA": root}
	found, err := browserExecutable("windows", func(k string) string { return env[k] })
	if err != nil || found != edge {
		t.Fatalf("edge discovery %s %v", found, err)
	}
	env[headlessBrowserPathEnv] = "relative.exe"
	if _, err = browserExecutable("windows", func(k string) string { return env[k] }); err == nil {
		t.Fatal("bad explicit browser override ignored")
	}
	if srv := (headlessRuntime{browser: edge, node: "node.exe", entry: "entry.js"}).server(t.TempDir()); slices.Contains(srv.Args, "--chrome-arg=--no-sandbox") || !slices.Contains(srv.Args, "--executablePath="+edge) {
		t.Fatal(srv.Args)
	}
	for version, want := range map[string]bool{"v20.18.0": false, "v20.19.0": true, "v21.9.0": false, "v22.11.0": false, "v22.12.0": true, "v24.0.0": true, "invalid": false} {
		if got := supportedNodeVersion(version); got != want {
			t.Errorf("version %s: %v", version, got)
		}
	}
	if verifiedSSHAgentHost("windows", "1.5.20") || !verifiedSSHAgentHost("darwin", "1.5.20") {
		t.Fatal("SSH validation leaked across host platforms")
	}
}
