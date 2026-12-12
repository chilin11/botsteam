package acp

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"botsteam/internal/safefile"
)

func enableWindowsNativeQuotaPreview(t *testing.T) {
	t.Helper()
	previous := windowsNativeQuotaPreview
	windowsNativeQuotaPreview = "1"
	t.Cleanup(func() { windowsNativeQuotaPreview = previous })
}

func TestWindowsNativeQuotaProfilesKeepAccountsAndLegacySeparate(t *testing.T) {
	enableWindowsNativeQuotaPreview(t)
	t.Setenv("SSH_AUTH_SOCK", "unexpected-agent")
	t.Setenv("GIT_ASKPASS", "unexpected-helper")
	m, legacy, _ := windowsVaultFixture(t)
	quotaRuntime(t, m, "1.5.27")
	m.pool.legacyLayoutFixture = false
	a, err := m.CreateAccount("Preview A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.CreateAccount("Preview B")
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := m.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmds := 0

	m.testQuotaProcess = func(cmd *exec.Cmd) (quotaProcess, error) {
		if !slices.Equal(cmd.Args, []string{path, "usage", "--json"}) {
			return nil, errors.New("wrong official quota command")
		}
		home := filepath.Dir(filepath.Dir(cmd.Dir))
		profile, app := accountProfilePaths(home, true)
		env := cmd.Environ()
		if slices.Contains(env, "SSH_AUTH_SOCK=unexpected-agent") || slices.Contains(env, "GIT_ASKPASS=unexpected-helper") {
			return nil, errors.New("quota inherited developer environment")
		}
		for _, want := range []string{"HOME=" + home, "USERPROFILE=" + home, "GEMINI_HOME=" + profile,
			"APPDATA=" + filepath.Join(home, "AppData", "Roaming"), forceFileTokenEnv + "=1"} {
			if !slices.Contains(env, want) {
				return nil, errors.New("wrong scope for " + strings.SplitN(want, "=", 2)[0])
			}
		}
		if _, e := os.Lstat(filepath.Join(cmd.Dir, ".gemini")); !errors.Is(e, os.ErrNotExist) {
			return nil, errors.New("unexpected temporary credential profile")
		}
		// Only this fixture reads its own synthetic marker. Production never
		// opens credentials, nor does it create a per-probe login profile.
		marker, e := os.ReadFile(filepath.Join(profile, app, "login-fixture"))
		if e != nil {
			return nil, e
		}
		_, _ = io.WriteString(cmd.Stdout, strings.ReplaceAll(quotaFixture, "All Models", string(marker)))
		cmds++
		done := make(chan struct{})
		close(done)
		return &quotaSupervisorFixture{done: done}, nil
	}
	for _, entry := range []Account{a, b} {
		if err := m.SelectAccount(entry.ID); err != nil {
			t.Fatal(err)
		}
		h, release, err := m.leaseAccount(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer release()
			if !h.ManagedNativeQuota() || filepath.Base(h.profileDir()) != ".gemini" || h.appDataDir() != nativeQuotaAppDir {
				t.Fatal("not the native layout")
			}
			temp, err := safefile.CreatePrivateDir(h.tempRoot(), "login-")
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(path, h.agyArgs(nil, "--login")...)
			cmd.Env = h.environment([]string{"HOME=outside", "USERPROFILE=outside", "LOCALAPPDATA=outside", "GEMINI_HOME=outside", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=0"}, temp)
			if err := h.protect(cmd); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(cmd.Env, "USERPROFILE="+h.privateRoot()) ||
				!slices.Contains(cmd.Env, "GEMINI_HOME="+h.profileDir()) ||
				slices.Contains(cmd.Env, "LOCALAPPDATA=outside") {
				t.Fatal("login has a different home than quota")
			}
			if err := safefile.CreatePrivateFile(filepath.Join(h.profileDir(), h.appDataDir(), "login-fixture"), []byte(entry.Name)); err != nil {
				t.Fatal(err)
			}
		}()
	}
	for _, entry := range []Account{a, b, a} {
		if err := m.SelectAccount(entry.ID); err != nil {
			t.Fatal(err)
		}
		h, err := m.AccountForAction(entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		s, err := h.RefreshNativeQuota(t.Context(), true)
		if err != nil || s.Status != "ok" || !slices.ContainsFunc(s.Groups, func(g QuotaGroup) bool { return g.Name == entry.Name }) {
			t.Fatalf("wrong quota for %q: %+v %v", entry.Name, s, err)
		}
	}
	if cmds < 2 {
		t.Fatal("both profiles must be probed")
	}
	if err := m.SelectAccount(legacy.ID); err != nil {
		t.Fatal(err)
	}
	s, err := m.RefreshNativeQuota(t.Context(), true)
	if err != nil || s.ReasonCode != "native_profile_required" {
		t.Fatalf("legacy native path: %+v %v", s, err)
	}
	if err := m.SelectAccount(a.ID); err != nil {
		t.Fatal(err)
	}
	reopened := NewManager(filepath.Dir(m.dir))
	if h, err := reopened.AccountForAction(a.ID); err != nil || !h.ManagedNativeQuota() {
		t.Fatalf("layout was not persisted: %v", err)
	}
}

func TestWindowsOrdinaryBuildKeepsLegacyNewAccountLayout(t *testing.T) {
	m, _, _ := windowsVaultFixture(t)
	quotaRuntime(t, m, "1.5.27")
	m.pool.legacyLayoutFixture = false
	a, err := m.CreateAccount("Ordinary")
	if err != nil {
		t.Fatal(err)
	}
	if a.ProfileLayout != "" || m.NativeQuotaForNewAccounts() || m.CompatibleWindowsRuntimeVersion() != "" {
		t.Fatalf("ordinary Windows build enabled the native-quota preview: %+v", a)
	}
}
