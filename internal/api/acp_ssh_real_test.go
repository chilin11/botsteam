//go:build darwin

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/acp"
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// In production os.Executable is the backend. In this opt-in acceptance it is
// the API test binary: route the same internal guard and stdio subcommands.
func init() {
	helper, err := acp.HelperMain(os.Args, os.Stdin, os.Stdout)
	if !helper {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// Optional two-turn editor acceptance. Uses the current user's normal official
// login. All workspace data, policy, history, SSH trust and grants are fixtures.
func TestRealAgySSHMCPEditorTwoTurns(t *testing.T) {
	if os.Getenv("BOTSTEAM_REAL_SSH_AGY") != "1" {
		t.Skip("set BOTSTEAM_REAL_SSH_AGY=1 for two real interactive editor test turns")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(home, "Library/Application Support/BotsTeam/.botsteam")
	prod := acp.NewManager(src)
	status := prod.Status()
	if !prod.SSHMCPAvailable() || status.Suspended != nil || status.SignedIn == nil || !*status.SignedIn {
		t.Fatal("a signed-in, unsuspended managed Antigravity installation on macOS is required")
	}
	bin, v, err := prod.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	d := filepath.Join(data, "antigravity", "versions", v)
	if err = os.MkdirAll(d, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Link(bin, filepath.Join(d, filepath.Base(bin))); err != nil {
		t.Fatal(err)
	}
	rec, err := os.ReadFile(filepath.Join(src, "antigravity", "active.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(data, "antigravity", "active.json"), rec, 0600); err != nil {
		t.Fatal(err)
	}
	manager := acp.NewManager(data)
	model := ""
	for _, m := range status.Models {
		if strings.HasPrefix(m.ID, "gemini-") {
			if model == "" || strings.Contains(m.ID, "flash-low") {
				model = m.ID
			}
			if strings.Contains(model, "flash-low") {
				break
			}
		}
	}
	if model == "" {
		t.Fatal("no Gemini model from official ACP discovery")
	}
	f := newLocalAgentSSHFixture(t)
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(context.Background()), 4*time.Minute)
	defer cancel()
	emp, err := f.db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.Disabled = false
	emp.ProviderID, emp.ModelID = acp.ProviderID, model
	emp.ToolCapabilities = []string{"files", "shell"}
	emp.Instructions = "Perform the user's SSH acceptance steps exactly using the supplied workspace tools."
	if err = f.db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	approved := map[string]int{}
	var broker *permissions.Broker
	broker = permissions.New(25*time.Second, func(r permissions.Request) {
		if r.Status != "pending" {
			return
		}
		// Exactly the native Remote SSH prompts: write and shell. Reads, lists
		// and searches never ask; any other prompt (e.g. an extra MCP consent)
		// is a regression in the user experience.
		ok := false
		switch r.Capability {
		case "file_write":
			ok = r.Resource == filepath.Join(f.remoteRoot, "result.txt")
		case "shell":
			ok = r.Resource == "cat result.txt"
		default:
			mu.Lock()
			approved["unexpected:"+r.Capability]++
			mu.Unlock()
		}
		if ok {
			mu.Lock()
			approved[r.Capability]++
			mu.Unlock()
		}
		_ = broker.Resolve(r.ID, ok)
	})
	type proof struct {
		run, socket string
		rc          remotessh.CleanupReceipt
	}
	proofs := make(chan proof, 2)
	var srv *Server
	sessions := filepath.Join(data, "sessions")
	eng := engine.NewEngine(f.db, engine.Options{SessionDir: sessions, RemoteWorkspace: f.svc.Workspace, SSHMCPAvailable: manager.SSHMCPAvailable, ACPTransport: manager.Factory, PrepareRun: func(c context.Context, task *core.Task, p *core.Project, bot *core.Employee, id string) (engine.RunSetup, error) {
		setup, err := srv.PrepareRemoteRun(c, task, p, bot, id, "")
		if err != nil {
			return setup, err
		}
		x := proof{run: id}
		client, finish := setup.ClientFactory, setup.CleanupProof
		setup.ClientFactory = func(cfg piruntime.Config) (*piruntime.Client, error) {
			start := cfg.TransportFactory
			cfg.TransportFactory = func(cx context.Context, actual piruntime.Config, w io.Writer) (piruntime.ProcessTransport, error) {
				if len(actual.Env) != 0 || actual.ACPRemoteSocket == "" {
					return nil, errors.New("unexpected Pi env or unbound SSH ACP")
				}
				x.socket = actual.ACPRemoteSocket
				return start(cx, actual, w)
			}
			return client(cfg)
		}
		setup.CleanupProof = func(cx context.Context) (json.RawMessage, error) {
			raw, e := finish(cx)
			if e == nil {
				e = json.Unmarshal(raw, &x.rc)
			}
			proofs <- x
			return raw, e
		}
		return setup, nil
	}})
	defer eng.Close(context.Background())
	srv = NewServer(f.db, eng, nil, f.remoteRoot)
	srv.ConfigureServices(Services{DataDir: data, Remote: f.svc, Permissions: broker})
	prev := proof{}
	prevSID := ""
	for turn := 1; turn <= 2; turn++ {
		file := fmt.Sprintf("turn%d-%s.txt", turn, core.NewID("fixture"))
		marker := core.NewID("proof")
		if err = os.WriteFile(filepath.Join(f.remoteRoot, file), []byte(marker), 0600); err != nil {
			t.Fatal(err)
		}
		action := "Call ssh_write with expected_version 'missing' to create result.txt"
		if turn == 2 {
			action = "Call ssh_read on result.txt to obtain its current version, then call ssh_edit on result.txt with that expected_version"
		}
		prompt := fmt.Sprintf("Use botsteam-ssh MCP only. Call ssh_list with path '.' to find the file starting with turn%d-, then ssh_read that file. %s, storing exactly the marker from that file, no newline. Finally call ssh_command with exactly `cat result.txt` (no sudo, no other command). Return only the command output. Do not guess values or use native tools.", turn, action)
		task, e := eng.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: f.project.ID, AssignedEmployeeID: emp.ID, Channel: core.ChannelDirect, Mode: core.ModeDirect, Title: prompt})
		if e != nil {
			t.Fatal(e)
		}
		for {
			task, e = f.db.GetTask(ctx, task.ID)
			if e != nil {
				t.Fatal(e)
			}
			if store.Terminal(task.Status) {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(150 * time.Millisecond):
			}
		}
		if task.Status != core.TaskCompleted || !strings.Contains(task.ResultSummary, marker) {
			events, _ := f.db.ListEvents(ctx, task.ID, 0, 200)
			for _, ev := range events {
				if strings.Contains(ev.Type, "tool") || strings.Contains(ev.Type, "failed") || strings.Contains(ev.Type, "model") {
					t.Log(ev.Type, store.BoundText(ev.Payload, 1024))
				}
			}
			for _, r := range broker.List(f.project.ID) {
				t.Log("approval", r.Capability, r.Status, r.Resource)
			}
			t.Fatalf("turn %d status=%s answer=%q", turn, task.Status, task.ResultSummary)
		}
		out, e := os.ReadFile(filepath.Join(f.remoteRoot, "result.txt"))
		if e != nil || string(out) != marker {
			t.Fatal("wrong remote disk contents", e, string(out))
		}
		var x proof
		select {
		case x = <-proofs:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if x.rc.Cleanup != "confirmed" || x.rc.RunHandle != x.run || x.run == prev.run || x.socket == prev.socket {
			t.Fatal("wrong SSH receipt or reused identity", x)
		}
		if _, e = os.Lstat(x.socket); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("socket not revoked", e)
		}
		var sid string
		e = filepath.WalkDir(sessions, func(p string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if !strings.HasSuffix(p, ".acp.json") {
				return nil
			}
			if sid != "" {
				return errors.New("multiple session sidecars")
			}
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			var x struct {
				ID string `json:"session_id"`
			}
			if e = json.Unmarshal(b, &x); e != nil {
				return e
			}
			sid = x.ID
			return nil
		})
		if e != nil || sid == "" || turn == 2 && sid != prevSID {
			t.Fatal("session continuity failed", e, prevSID, sid)
		}
		prev, prevSID = x, sid
		mu.Lock()
		writes, shell := approved["file_write"], approved["shell"]
		var extra []string
		for k := range approved {
			if strings.HasPrefix(k, "unexpected:") {
				extra = append(extra, k)
			}
		}
		mu.Unlock()
		if writes < turn || shell < turn || len(extra) > 0 {
			t.Fatalf("approvals after turn %d: writes=%d shell=%d extra=%v", turn, writes, shell, extra)
		}
		t.Logf("turn %d real %s: remote bytes and command matched; session %s, distinct run %s, cleanup confirmed", turn, model, sid, x.run)
	}
}
