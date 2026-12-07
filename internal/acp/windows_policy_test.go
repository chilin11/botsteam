package acp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWindowsLocalAccountConsentAndIsolationGuard(t *testing.T) {
	data := t.TempDir()
	m := NewManager(data)
	m.hostOS = "windows"
	signed := true
	m.writeProbe(probeCache{Account: "old-fixture", SignedIn: &signed})
	if m.AccountReady() || !errors.Is(m.StartLogin(), ErrLocalAccountConsent) || !errors.Is(m.LocalAdmission(), ErrLocalAccountConsent) {
		t.Fatal("old probe bypassed consent")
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
	if err != nil {
		t.Fatal(err)
	}
	if account.managed() {
		t.Fatal("bound non-default account")
	}
	if !errors.Is(restart.SetLocalAccountConsent(false), ErrBusy) {
		t.Fatal("revoked while Run acquired account")
	}
	release()
	if _, err = restart.CreateAccount("fixture"); !errors.Is(err, errNoIsolatedAccounts) {
		t.Fatalf("create %v", err)
	}
	for _, err := range []error{restart.SelectAccount("local"), restart.DeleteAccount("local"), restart.SetAutoRotate(true), account.Logout(context.Background())} {
		if err == nil {
			t.Fatal("platform management restriction bypassed")
		}
	}
	if err = restart.SetLocalAccountConsent(false); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(m.LocalAdmission(), ErrLocalAccountConsent) {
		t.Fatal("revoked consent remained active")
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
