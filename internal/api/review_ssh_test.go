//go:build linux || darwin

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
)

// Exercise the real SSH loopback binding; no model or external account needed.
func TestReviewSSHBindings(t *testing.T) {
	for _, mode := range []string{"pi", "acp"} {
		t.Run(mode, func(t *testing.T) {
			f := newLocalAgentSSHFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			emp, err := f.db.GetEmployee(ctx, "bot_reviewer")
			if err != nil || emp == nil {
				t.Fatal(err)
			}
			emp.ToolCapabilities = []string{"review", "files", "shell", "browser", "computer"}
			if mode == "acp" {
				emp.ProviderID, emp.ModelID = core.ACPProviderID, "fixture"
			}
			task := &core.Task{ID: "gate", ParentID: "leader", Kind: core.TaskKindReview, Mode: core.ModeDirect, AssignedEmployeeID: emp.ID, ProjectID: f.project.ID} // legacy read_only=false
			broker := permissions.New(time.Second, nil)
			eng := engine.NewEngine(f.db, engine.Options{PiPath: "/unused"})
			defer eng.Close(context.Background())
			srv := NewServer(f.db, eng, nil, f.remoteRoot)
			srv.ConfigureServices(Services{Remote: f.svc, Permissions: broker, DataDir: t.TempDir(), ExtensionPath: "unused"})
			setup, err := srv.PrepareRemoteRun(ctx, task, f.project, emp, "gate-run", "http://localhost/api/runtime")
			if err != nil {
				t.Fatal(err)
			}
			defer setup.Cleanup()
			if mode == "pi" {
				var names []string
				if err := json.Unmarshal([]byte(setup.Env["BOTSTEAM_SSH_TOOLS"]), &names); err != nil {
					t.Fatal(err)
				}
				if !slices.Contains(names, "read") || !slices.Contains(names, "task_result") || !slices.Contains(names, "memory_list") {
					t.Fatal(names)
				}
				for _, name := range names {
					if !permissions.ReviewTool(name) {
						t.Fatal(name)
					}
				}
				run, err := broker.Lookup(setup.Env["BOTSTEAM_RUN_TOKEN"])
				if err != nil || !run.ReviewOnly || !run.ReadOnly {
					t.Fatal("missing SSH review mode", err)
				}
				for path, body := range map[string]string{"authorize": `{"tool":"read","call_id":"local","input":{"path":"input.txt"}}`, "ssh-tool": `{"name":"bash","call_id":"shell","args":{"command":"pwd"}}`, "file": `{"name":"write","call_id":"write","args":{"path":"input.txt","content":"x"}}`, "browser": `{}`, "tool": `{"name":"GenerateImages","args":{}}`} {
					w := httptest.NewRecorder()
					srv.serveRuntime(w, httptest.NewRequest("POST", "/api/runtime/"+path, strings.NewReader(body)), run)
					if w.Code != 403 {
						t.Fatal(path, w.Code, w.Body.String())
					}
				}
			} else {
				stop := errors.New("captured bound config")
				var socket string
				client, err := setup.ClientFactory(piruntime.Config{ProviderID: emp.ProviderID, ModelID: emp.ModelID, ACPDeliverySocket: setup.ACPDeliverySocket, TransportFactory: func(_ context.Context, cfg piruntime.Config, _ io.Writer) (piruntime.ProcessTransport, error) {
					if cfg.Env["BOTSTEAM_REVIEW_ONLY"] != "1" || cfg.Env["BOTSTEAM_READ_ONLY"] != "1" || len(cfg.Env) != 2 || cfg.ACPCoordinatorSocket != "" {
						t.Error("invalid review transport mode")
					}
					socket = cfg.ACPRemoteSocket
					return nil, stop
				}})
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				if err := client.Start(ctx); !errors.Is(err, stop) {
					t.Fatal(err)
				}
				setup.RemoteReady()
				for endpoint, want := range map[string]int{socket: 4, setup.ACPDeliverySocket: 6} {
					conn, err := net.DialTimeout("unix", endpoint, time.Second)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
					if err = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}); err != nil {
						t.Fatal(err)
					}
					var reply struct {
						Result struct{ Tools []struct{ Name string } }
					}
					if err = dec.Decode(&reply); err != nil || len(reply.Result.Tools) != want {
						t.Fatal(reply, err)
					}
					for _, tool := range reply.Result.Tools {
						if !slices.Contains([]string{"ssh_list", "ssh_read", "ssh_grep", "ssh_find", "memory_list", "memory_search", "skill_read", "skill_list", "task_result", "task_history"}, tool.Name) {
							t.Fatal(tool.Name)
						}
					}
				}
			}
			if _, err := setup.CleanupProof(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestACPSharedMemoryHostOptions(t *testing.T) {
	for _, member := range []bool{true, false} {
		for _, name := range []string{"memory_list", "memory_search", "task_result", "memory_save"} {
			raw, err := acpKnowledgeArgs(name, json.RawMessage(`{}`), member)
			var fields map[string]bool
			if err != nil || json.Unmarshal(raw, &fields) != nil || fields["allow_deferred"] != (name == "memory_search") || fields["reply_only"] != (member && name == "task_result") {
				t.Fatal(member, name, string(raw), err)
			}
		}
	}
	task := &core.Task{ID: "read-only", ProjectID: "project", AssignedEmployeeID: "leader", Mode: core.ModeLeader, ReadOnly: true}
	emp := &core.Employee{ID: "leader", Role: "leader", ProviderID: core.ACPProviderID, ToolCapabilities: []string{"planning"}}
	if isACPCoordinator(task, &core.Project{ID: task.ProjectID, LeaderEmployeeID: emp.ID}, emp, "run") {
		t.Fatal("read-only task admitted to writable coordinator catalog")
	}
}
