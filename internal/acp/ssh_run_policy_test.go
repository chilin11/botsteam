package acp

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHRunGuardChecksNativeConversationAndRevocation(t *testing.T) {
	p := &agentProc{sshBinding: filepath.Join(privatePolicyFixture(t), sshBindingFile)}
	t.Setenv(sshBindingEnv, p.sshBinding)
	check := func(fields, name string, want bool) {
		t.Helper()
		var output bytes.Buffer
		input := "{" + fields + `"toolCall":{"name":"` + name + `"}}`
		if err := SSHRunGuard(strings.NewReader(input), &output); err != nil || strings.Contains(output.String(), `"allow"`) != want {
			t.Fatalf("%s: %s (%v)", input, output.String(), err)
		}
	}
	const id = `"conversationId":"our-session",`
	const ssh = "mcp_botsteam-ssh_ssh_list"
	const team = "mcp_botsteam-coordinator_team_list"
	check(id, ssh, false)
	for _, coordinator := range []bool{false, true} {
		if err := p.bindSSHSession("our-session", coordinator); err != nil {
			t.Fatal(err)
		}
		check(id, ssh, true)
		check(id, team, coordinator)
		check(id, "mcp_botsteam-coordinator_memory_list", coordinator)
		check(id, "run_command", false)
		check(`"conversationId":"other-session",`, ssh, false)
		check(`"ConversationId":"our-session",`, ssh, false)
		check(id+id, ssh, false)
		check("", ssh, false)
	}
	check(id, "mcp_botsteam-tools_task_result", false)
	if err := p.bindSSHSession("our-session", false, true); err != nil {
		t.Fatal(err)
	}
	check(id, "mcp_botsteam-tools_task_result", true)
	check(id, "mcp_botsteam-tools_memory_search", true)
	check(id, "mcp_botsteam-tools_memory_list", true)
	check(id, "mcp_botsteam-tools_memory_list_extra", false)
	check(`"conversationId":"other-session",`, "mcp_botsteam-tools_memory_list", false)
	check(id, "mcp_botsteam-tools_team_list", false)
	check(id, "mcp_botsteam-tools_memory_save_extra", false)
	check(id, team, false)
	check(`"conversationId":"other-session",`, "mcp_botsteam-tools_task_result", false)
	check("", "mcp_botsteam-tools_task_result", false)
	p.revokeSSHSession()
	check(id, ssh, false)
	check(id, "mcp_botsteam-tools_task_result", false)
}

func TestSSHWindowsBaseLimitsInheritance(t *testing.T) {
	for _, shared := range []bool{false, true} {
		env := windowsServiceBase([]string{"HOME=profile", "userprofile=profile", "AppData=profile", "PaTh=untrusted", "CoMsPeC=untrusted", "ssh_auth_sock=untrusted", "Git_AskPass=untrusted", "node_options=untrusted", "PYTHONPATH=untrusted", "AGY_CONFIG=untrusted", "BOTSTEAM_ACP_SSH_BINDING=untrusted", "custom_secret=untrusted", "=C:=untrusted", "HTTPS_PROXY=proxy", "TEMP=temp"}, shared)
		got := strings.Join(env, ";")
		if strings.Contains(got, "untrusted") || strings.Contains(got, "profile") != shared || !strings.Contains(got, "HTTPS_PROXY=proxy") || !strings.Contains(got, "TEMP=temp") {
			t.Fatalf("unexpected inheritance for shared=%v", shared)
		}
	}
}
