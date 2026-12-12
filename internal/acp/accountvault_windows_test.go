package acp

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/safefile"
	"golang.org/x/sys/windows"
)

func windowsVaultFixture(t *testing.T) (m *Manager, a Account, dir string) {
	t.Helper()
	m = NewManager(t.TempDir())
	m.testIsolation = func() IsolationStatus { return isolationReady }
	m.pool.legacyLayoutFixture = true
	a, err := m.CreateAccount("Fixture")
	if err != nil {
		t.Fatal(err)
	}
	return m, a, filepath.Join(m.dir, "accounts", a.ID)
}

func TestWindowsAccountVaultLeaseAndEnvironment(t *testing.T) {
	m, a, dir := windowsVaultFixture(t)
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	h, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err = openAccountVault(dir); !errors.Is(err, errWindowsVaultInUse) {
		t.Fatalf("second owner was not locked out: %v", err)
	}
	again, second, err := m.leaseAccount(t.Context(), false)
	if err != nil || again != h {
		t.Fatal("two Runs did not share the vault", err)
	}
	second()
	home := h.privateRoot()
	if home != filepath.Join(dir, "home") || safefile.CheckPrivateDir(home) != nil {
		t.Fatal("wrong private fixed home")
	}
	temp, err := safefile.CreatePrivateDir(h.tempRoot(), "run-")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"aGy_cLi_force_file_token_storage=0", "GOOGLE_API_KEY=fixture", "GeMiNi_HOME=outside", "BOTSTEAM_RUN_TOKEN=fixture", "SSH_CONNECTION=outside", "ssh_client=outside", "SSH_TTY=outside", "HOME=host-home", "USERPROFILE=host-profile", "APPDATA=host-roaming", "LOCALAPPDATA=host-local", "Path=old", "PATH=native", "=C:=C:\\"}
	path := filepath.Join(m.dir, "agy.exe")
	cmd := exec.Command(path, h.agyArgs(nil)...)
	cmd.Env = h.environment(env, temp)
	if err := h.protect(cmd); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1", "GEMINI_HOME=" + h.profileDir(), "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TMPDIR=" + temp, "TMP=" + temp, "TEMP=" + temp, "NO_COLOR=1", "HOME=host-home", "USERPROFILE=host-profile", "APPDATA=host-roaming", "LOCALAPPDATA=host-local", "PATH=native", "=C:=C:\\"} {
		found := 0
		for _, v := range cmd.Env {
			if v == expected {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("expected once: %q in %q", expected, cmd.Env)
		}
	}
	if len(cmd.Env) != 13 {
		t.Fatalf("unexpected inherited values: %q", cmd.Env)
	}
	for _, args := range [][]string{
		{"acp", "--gemini-dir", filepath.Join(m.dir, "profile")},
		{"acp", "--gemini-dir", h.profileDir(), "--gemini-dir=" + m.dir},
		{"acp", "--gemini-dir=" + h.profileDir()},
	} {
		bad := exec.Command(path, args...)
		bad.Env = h.environment(env, temp)
		if err := h.protect(bad); err == nil {
			t.Fatalf("accepted profile escape: %q", args)
		}
	}
	for _, v := range m.environment(env, temp) {
		if strings.HasPrefix(strings.ToUpper(v), forceFileTokenEnv+"=") {
			t.Fatal("shared local account inherited forced file storage")
		}
	}
	release()
	if err := isolateAccountCommand(cmd, home); err == nil {
		t.Fatal("revoked vault lease still usable")
	}
	if _, close, err := openAccountVault(dir); err != nil {
		t.Fatal("failed to reacquire released lease", err)
	} else {
		_ = close()
	}
}

func windowsJunction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("create fixture junction: %v %s", err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

func TestWindowsQuotaIsolationRequiresLiveLeaseAndPrivateTemp(t *testing.T) {
	m, a, _ := windowsVaultFixture(t)
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	h, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	home := h.privateRoot()
	usage, err := safefile.CreatePrivateDir(h.tempRoot(), "usage-")
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(usage, "tmp")
	if err := safefile.CreatePrivateNamedDir(tmp); err != nil {
		t.Fatal(err)
	}
	command := func(dir string) *exec.Cmd {
		cmd := exec.Command(filepath.Join(m.dir, "agy.exe"), "usage", "--json")
		cmd.Dir = dir
		cmd.Env = h.environment([]string{"USERPROFILE=host", "APPDATA=host", "agy_cli_force_file_token_storage=0", "GOOGLE_API_KEY=fixture"}, tmp)
		return cmd
	}
	cmd := command(usage)
	if err := isolateUsageCommand(cmd, home, usage); err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{"HOME=" + usage, "USERPROFILE=" + usage, "TMPDIR=" + tmp, "TMP=" + tmp, "TEMP=" + tmp, forceFileTokenEnv + "=1"} {
		if !strings.Contains("\n"+strings.Join(cmd.Env, "\n")+"\n", "\n"+wanted+"\n") {
			t.Fatalf("missing %s from quota environment", wanted)
		}
	}
	for _, env := range cmd.Env {
		if strings.HasSuffix(env, "=host") || strings.HasSuffix(env, "=fixture") {
			t.Fatal("host identity environment leaked")
		}
	}
	if err := isolateUsageCommand(command(home), home, home); err == nil {
		t.Fatal("accepted a usage HOME outside home\\tmp")
	}
	makeWindowsFixtureNonPrivate(t, tmp)
	if err := isolateUsageCommand(command(usage), home, usage); err == nil {
		t.Fatal("accepted a non-private TMPDIR")
	}
	release()
	if err := isolateUsageCommand(command(usage), home, usage); err == nil {
		t.Fatal("accepted a stale lease")
	}
}

func TestWindowsAccountVaultRejectsReparseAndNonPrivateACL(t *testing.T) {
	for _, leaf := range []string{"accounts", "home", "profile", ".lease.lock"} {
		t.Run(leaf, func(t *testing.T) {
			_, _, dir := windowsVaultFixture(t)
			var path string
			switch leaf {
			case "accounts":
				path = filepath.Dir(dir)
			case "home", ".lease.lock":
				path = filepath.Join(dir, leaf)
				for _, parent := range []string{filepath.Dir(dir), dir} {
					if err := safefile.EnsurePrivateDir(parent); err != nil {
						t.Fatal(err)
					}
				}
			case "profile":
				path = filepath.Join(dir, "home", leaf)
				for _, parent := range []string{filepath.Dir(dir), dir, filepath.Dir(path)} {
					if err := safefile.EnsurePrivateDir(parent); err != nil {
						t.Fatal(err)
					}
				}
			}
			windowsJunction(t, path, t.TempDir())
			if _, close, err := openAccountVault(dir); err == nil {
				_ = close()
				t.Fatal("accepted a reparse point")
			}
		})
	}
	t.Run("non-private", func(t *testing.T) {
		_, _, dir := windowsVaultFixture(t)
		for _, p := range []string{filepath.Dir(dir), dir} {
			if err := safefile.EnsurePrivateDir(p); err != nil {
				t.Fatal(err)
			}
		}
		makeWindowsFixtureNonPrivate(t, dir)
		if _, close, err := openAccountVault(dir); err == nil {
			_ = close()
			t.Fatal("accepted an ACL granting everyone access")
		}
	})
}

func makeWindowsFixtureNonPrivate(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsAccountRegistrySerializesConcurrentDeletes(t *testing.T) {
	first, a, _ := windowsVaultFixture(t)
	b, err := first.CreateAccount("B")
	if err != nil {
		t.Fatal(err)
	}
	second := NewManager(filepath.Dir(first.dir))
	entered, complete := make(chan struct{}), make(chan struct{})
	first.pool.removeVault = func(string) error { close(entered); <-complete; return nil }
	one, two := make(chan error, 1), make(chan error, 1)
	go func() { one <- first.DeleteAccount(a.ID) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(complete)
		t.Fatal("first delete never entered its transaction")
	}
	go func() { two <- second.DeleteAccount(b.ID) }()
	select {
	case err := <-two:
		close(complete)
		<-one
		t.Fatalf("second deletion escaped first transaction: %v", err)
	case <-time.After(50 * time.Millisecond):
		close(complete)
	}
	if err := <-one; err != nil {
		t.Fatal(err)
	}
	if err := <-two; err != nil {
		t.Fatal(err)
	}
	if records, _, err := first.Accounts(); err != nil || len(records) != 1 || records[0].ID != localAccount {
		t.Fatalf("a deleted account was written back: %+v %v", records, err)
	}
}

func TestWindowsAccountOpenRestoresPendingVaultBeforeCreatingHome(t *testing.T) {
	m, a, dir := windowsVaultFixture(t)
	home, closeVault, err := openAccountVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "marker")
	if err := safefile.CreatePrivateFile(marker, []byte("old profile")); err != nil {
		_ = closeVault()
		t.Fatal(err)
	}
	_ = closeVault()
	tomb := filepath.Join(filepath.Dir(dir), ".deleting-"+a.ID+"-"+strings.Repeat("1", 24))
	if err := os.Rename(dir, tomb); err != nil {
		t.Fatal(err)
	}
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	_, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got, err := os.ReadFile(marker); err != nil || string(got) != "old profile" {
		t.Fatalf("existing Manager created a blank profile instead of restoring the vault: %q %v", got, err)
	}
}

func TestWindowsAccountNewLoginDoesNotPublishUnsafeVault(t *testing.T) {
	m, a, dir := windowsVaultFixture(t)
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	m.testCommand = func(...string) *exec.Cmd { t.Fatal("unsafe account reached command launch"); return nil }
	accountsDir := filepath.Dir(dir)
	if err := safefile.EnsurePrivateDir(accountsDir); err != nil {
		t.Fatal(err)
	}
	makeWindowsFixtureNonPrivate(t, accountsDir)
	if err := m.NewAccountAndLogin(); err == nil {
		t.Fatal("nonprivate account parent was accepted")
	}
	if records, active, err := m.Accounts(); err != nil || len(records) != 2 || active != a.ID {
		t.Fatalf("failed add changed the registry: %+v %s %v", records, active, err)
	}
}

func TestWindowsAccountVaultRecoversStartupTombstones(t *testing.T) {
	m, a, dir := windowsVaultFixture(t)
	_, release, err := openAccountVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = release()
	parent := filepath.Dir(dir)
	tomb := filepath.Join(parent, ".deleting-"+a.ID+"-"+strings.Repeat("0", 24))
	if err := os.Rename(dir, tomb); err != nil {
		t.Fatal(err)
	}
	_ = NewManager(filepath.Dir(m.dir))
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("startup lost data for a deletion that did not commit", err)
	}
	// Simulate a crash after committing the registry but before async cleanup.
	if err := os.Rename(dir, tomb); err != nil {
		t.Fatal(err)
	}
	if err := m.saveAccounts(accountList{Active: localAccount, Items: []Account{{ID: localAccount, Name: "Local"}}}); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	fixture := filepath.Join(outside, "keep")
	if err := os.WriteFile(fixture, []byte("not a credential"), 0600); err != nil {
		t.Fatal(err)
	}
	windowsJunction(t, filepath.Join(tomb, "outside"), outside)
	_ = NewManager(filepath.Dir(m.dir))
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Lstat(tomb); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup did not finish committed deletion")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Fatal("retirement followed a junction outside the vault", err)
	}
}

func TestWindowsAccountVaultDeletionIsTransactional(t *testing.T) {
	m, a, dir := windowsVaultFixture(t)
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	home, release, err := openAccountVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteAccount(a.ID); !errors.Is(err, errWindowsVaultInUse) {
		_ = release()
		t.Fatalf("deleted a leased account: %v", err)
	}
	secretFixture := filepath.Join(home, "profile", "fixture")
	if err := safefile.CreatePrivateFile(secretFixture, []byte("not a credential")); err != nil {
		_ = release()
		t.Fatal(err)
	}
	_ = release()
	busy, _, err := windowsOpenPath(secretFixture, false, windows.GENERIC_READ, windows.FILE_SHARE_READ)
	if err != nil {
		t.Fatal(err)
	}
	deleteErr := m.DeleteAccount(a.ID)
	_ = busy.Close()
	if !errors.Is(deleteErr, errWindowsVaultOccupied) {
		t.Fatalf("changed an account with an occupied file: %v", deleteErr)
	}
	if _, active, _ := m.Accounts(); active != a.ID {
		t.Fatal("rename failure changed the registry")
	}
	failCommit := errors.New("simulated registry failure")
	if err := deleteAccountVault(dir, func() error { return failCommit }); !errors.Is(err, failCommit) {
		t.Fatalf("commit failure: %v", err)
	}
	if _, err := os.Stat(secretFixture); err != nil {
		t.Fatal("registry rollback lost the directory", err)
	}
	if err := m.DeleteAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, active, _ := m.Accounts(); active != localAccount {
		t.Fatal("delete did not change selection")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		entries, err := os.ReadDir(filepath.Dir(dir))
		if err == nil && len(entries) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tombstone did not retire: %v %v", entries, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWindowsSSHIsolatedBinding(t *testing.T) {
	m, a, _ := windowsVaultFixture(t)
	installSSHRuntimeFixture(t, m, "1.5.27")
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	h, release, err := m.leaseAccount(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	tmp, err := safefile.CreatePrivateDir(h.tempRoot(), "run-")
	if err != nil {
		t.Fatal(err)
	}
	cwd := privatePolicyFixture(t)
	cmd, err := h.sshCommandMode(cwd, tmp, false)
	if err != nil {
		t.Fatal(err)
	}
	p := agentProc{sshBinding: filepath.Join(tmp, sshBindingFile)}
	t.Setenv(sshBindingEnv, "stale")
	if err = h.prepareAgentEnvironment(cmd, tmp, p.sshBinding); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, kv := range cmd.Env {
		if strings.HasPrefix(strings.ToUpper(kv), "BOTSTEAM_") {
			count++
			if kv != sshBindingEnv+"="+p.sshBinding {
				t.Fatal("unexpected inherited binding")
			}
		}
	}
	if count != 1 {
		t.Fatal("isolated launch stripped its own binding")
	}
	if err = p.bindSSHSession("active-session", false); err != nil {
		t.Fatal(err)
	}
	defer p.revokeSSHSession()
	if readSSHRunBinding(p.sshBinding).SessionID != "active-session" {
		t.Fatal("binding not readable")
	}
	makeWindowsFixtureNonPrivate(t, p.sshBinding)
	if readSSHRunBinding(p.sshBinding).SessionID != "" {
		t.Fatal("non-private binding accepted")
	}
}
