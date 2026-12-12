package acp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"botsteam/internal/safefile"
	"golang.org/x/sys/windows"
)

// The test executable doesn't have the desktop backend's main. Dispatch the
// production guard only in the child explicitly selected by the test below.
func TestWindowsSSHGuardProcess(t *testing.T) {
	if os.Getenv("ACP_TEST_GUARD_CHILD") != "1" {
		t.Skip("guard helper")
	}
	handled, err := HelperMain([]string{os.Args[0], runGuardCommand}, os.Stdin, os.Stdout)
	if !handled || err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestWindowsSSHHookViaCmd(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Include spaces and shell punctuation as in unpacked desktop paths.
	path := filepath.Join(privatePolicyFixture(t), "BotsTeam (test) & helper.exe")
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	command, err := sshHookCommand("windows", path)
	if err != nil {
		t.Fatal(err)
	}
	command = strings.Replace(command, runGuardCommand, "-test.run=TestWindowsSSHGuardProcess", 1)
	p := agentProc{sshBinding: filepath.Join(privatePolicyFixture(t), sshBindingFile)}
	if err = p.bindSSHSession("test-session", false); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sshBindingEnv, p.sshBinding)
	t.Setenv("ACP_TEST_GUARD_CHILD", "1")
	check := func(name, want string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), filepath.Join(system, "cmd.exe"))
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
		cmd.Stdin = strings.NewReader(`{"conversationId":"test-session","toolCall":{"name":"` + name + `"}}`)
		raw, err := cmd.CombinedOutput()
		var result struct{ Decision string }
		if err != nil || json.Unmarshal(raw, &result) != nil || result.Decision != want {
			t.Fatalf("hook: %s %v", raw, err)
		}
	}
	check("mcp_botsteam-ssh_ssh_list", "allow")
	check("run_command", "deny")
	p.revokeSSHSession()
	check("mcp_botsteam-ssh_ssh_list", "deny")
}

func TestWindowsSSHConcurrentAccountPolicies(t *testing.T) {
	m, a, _ := windowsVaultFixture(t)
	b, err := m.CreateAccount("B")
	if err != nil {
		t.Fatal(err)
	}
	installSSHRuntimeFixture(t, m, "2.0.0")
	cwd := privatePolicyFixture(t)
	var temps []string
	for i, account := range []Account{a, b} {
		if err = m.SelectAccount(account.ID); err != nil {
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
		leader := i == 0
		cmd, err := h.sshCommandMode(cwd, tmp, leader, !leader)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			other := temps[0]
			if h.prepareAgentEnvironment(cmd, tmp, filepath.Join(other, sshBindingFile)) == nil {
				t.Fatal("accepted sibling binding")
			}
			foreign := *cmd
			foreign.Args = slices.Clone(cmd.Args)
			foreign.Args[2] = filepath.Join(other, "ssh-settings.json")
			if h.prepareAgentEnvironment(&foreign, other, filepath.Join(other, sshBindingFile)) == nil {
				t.Fatal("accepted sibling tmp")
			}
			if h.prepareAgentEnvironment(&foreign, tmp, filepath.Join(tmp, sshBindingFile)) == nil {
				t.Fatal("accepted sibling settings")
			}
		}
		cmd.Env = []string{"USERPROFILE=host-profile", "SSH_AUTH_SOCK=host-agent", "GIT_ASKPASS=host-helper", "PATH=host-tools"}
		if err = h.prepareAgentEnvironment(cmd, tmp, filepath.Join(tmp, sshBindingFile)); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(cmd.Env, "USERPROFILE="+tmp) || !slices.Contains(cmd.Env, "GEMINI_HOME="+h.profileDir()) || strings.Contains(strings.Join(cmd.Env, "\n"), "=host-") {
			t.Fatal("inherited host profile or lost account identity")
		}
		if unlock, err := pinSSHPolicy(cwd, tmp, !leader, leader); err == nil {
			unlock()
			t.Fatal("wrong role accepted")
		}
		unlock, err := pinSSHPolicy(cwd, tmp, leader, !leader)
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		temps = append(temps, tmp)
	}
	for _, path := range []string{filepath.Join(cwd, ".agents", "hooks.json"), filepath.Join(temps[0], "ssh-settings.json"), filepath.Join(temps[1], "ssh-settings.json")} {
		if err := os.WriteFile(path, []byte("changed"), 0600); err == nil {
			t.Fatal("policy writable during Run")
		}
		if err := os.Rename(path, path+".old"); err == nil {
			t.Fatal("policy replaceable during Run")
		}
	}
}
