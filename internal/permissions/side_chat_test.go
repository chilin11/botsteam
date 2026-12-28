package permissions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/core"
)

type sideChatPolicies struct {
	ProjectPolicyStore
	row ProjectPolicyRecord
}

func (p *sideChatPolicies) ProjectPolicy(context.Context, string) (ProjectPolicyRecord, error) {
	return p.row, nil
}

func TestSideChatReadOnlyLivePolicy(t *testing.T) {
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	view := filepath.Join(root, "worktree")
	if err = os.Mkdir(view, 0700); err != nil {
		t.Fatal(err)
	}
	employee := &core.Employee{ID: "bot", ProviderID: "p", ModelID: "m", ToolCapabilities: []string{"files", "shell", "planning"}}
	b := New(time.Second, func(Request) { t.Error("side chat produced audit") })
	policies := &sideChatPolicies{row: ProjectPolicyRecord{BindingRevision: 5, Explicit: true, Policy: Policy{ProjectID: "p", Root: root}}}
	b.policyStore = policies
	reg := SideChatRegistration{ProjectID: "p", Employee: employee, Root: root, ViewRoot: view, BindingRevision: 5}
	run, token, release, err := b.RegisterSideChat(ctx, reg)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if !run.IsSideChat() || run.TaskID != "" || !run.ReadOnly || run.AutoApprove || run.ReviewOnly || len(run.MCPServers) > 0 || !run.AllowsTool("read") {
		t.Fatal("invalid side chat identity")
	}
	var decoded Run
	if err = json.Unmarshal([]byte(`{"sideChat":true,"side_chat":true,"SideChat":true}`), &decoded); err != nil || decoded.IsSideChat() {
		t.Fatal("spoofed registration")
	}
	for _, name := range []string{"tool_search", "ls", "memory_search", "task_result", "ask_user", "delegate_tasks", "code_query", "bash", "write", "Browser", "codemode", "mcp__foo", "future"} {
		if run.AllowsTool(name) {
			t.Error(name)
		}
	}
	for cap := range capabilities {
		if run.AllowsPermission(cap) != (cap == "file_read") {
			t.Error(cap)
		}
	}
	read := func(path string) error { return b.AuthorizeSideChatRead(run, employee, view, path) }
	if !errors.Is(read("ok.txt"), ErrDenied) {
		t.Fatal("missing standing grant")
	}
	policies.row.Capabilities = []string{"file_read", "shell"}
	if err = read("src/a.go"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"../a", "./a", "a/../b", ".env", ".git/config", ".npmrc", "/absolute", "a\\b", "C:/data", "."} {
		if read(path) == nil {
			t.Error(path)
		}
	}
	if b.AuthorizeSideChatRead(run, employee, root, "ok.txt") == nil {
		t.Fatal("view fallback")
	}
	if b.Ask(ctx, run, "file_read", "ok.txt", "reason") == nil || b.Begin(ctx, run, "call") == nil || b.BeginFile(ctx, run, "write", filepath.Join(view, "a")) == nil || len(b.List("p")) != 0 || len(b.Claims("p")) != 0 {
		t.Fatal("generic permission path admitted")
	}
	employee.ToolCapabilities = []string{}
	if read("ok.txt") == nil {
		t.Fatal("role revoked")
	}
	employee.ToolCapabilities = []string{"files"}
	policies.row.Capabilities = nil
	if read("ok.txt") == nil {
		t.Fatal("policy revoked")
	}
	policies.row.Capabilities = []string{"file_read"}
	if err = os.Rename(view, view+"-old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(view, 0700); err != nil {
		t.Fatal(err)
	}
	if read("ok.txt") == nil {
		t.Fatal("directory identity replaced")
	}
	policies.row.BindingRevision++
	if _, err = b.Lookup(token); !errors.Is(err, ErrInactive) {
		t.Fatal("revision changed", err)
	}
	if _, _, _, err = b.RegisterSideChat(ctx, reg); !errors.Is(err, ErrInactive) {
		t.Fatal("stale binding registered", err)
	}
}

func TestSideChatRemoteAndNoWorkspace(t *testing.T) {
	b := New(time.Second, nil)
	ctx := context.Background()
	emp := &core.Employee{ID: "bot", ProviderID: "p", ModelID: "m"}
	reg := SideChatRegistration{ProjectID: "p", Employee: emp}
	run, _, release, err := b.RegisterSideChat(ctx, reg)
	if err != nil {
		t.Fatal(err)
	}
	if run.AllowsTool("read") || b.AuthorizeSideChatRead(run, emp, "", "a") == nil {
		t.Fatal("directoryless read")
	}
	release()
	root := RemoteRootKey("host", "workspace")
	reg.Root, reg.ViewRoot = root, root
	b.policies = map[string]Policy{"p": {ProjectID: "p", Root: root, Capabilities: []string{"file_read"}}}
	run, _, release, err = b.RegisterSideChat(ctx, reg)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.AuthorizeSideChatRead(run, emp, root, "a"); err != nil {
		t.Fatal(err)
	}
	if b.AuthorizeSideChatRead(run, emp, RemoteRootKey("host", "other"), "a") == nil {
		t.Fatal("other SSH identity")
	}
	release()
	if b.AuthorizeSideChatRead(run, emp, root, "a") == nil {
		t.Fatal("released identity")
	}
}
