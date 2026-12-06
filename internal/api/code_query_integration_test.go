//go:build linux || darwin

package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
)

// The optional acceptance runs real native language servers on two separate
// workspaces over the same authenticated local API and loopback SSH transport.
// Supply an isolated HOME when opting into first-use component downloads.
func TestDefaultCodeQueriesLocalAndLoopbackSSH(t *testing.T) {
	f := newLocalAgentSSHFixture(t)
	ctx := context.Background()
	var broker *permissions.Broker
	allow := false
	broker = permissions.New(10*time.Second, func(r permissions.Request) {
		if r.Status == "pending" {
			_ = broker.Resolve(r.ID, allow)
		}
	})
	srv := NewServer(f.db, nil, nil, f.dir)
	srv.ConfigureServices(Services{Remote: f.svc, Permissions: broker, DataDir: filepath.Join(f.dir, "data"), ExtensionPath: "fixture"})
	localRoot := filepath.Join(f.dir, "local-project")
	if err := os.Mkdir(localRoot, 0700); err != nil {
		t.Fatal(err)
	}
	local, err := f.db.GetProject(ctx, "proj_botsteam")
	if err != nil {
		t.Fatal(err)
	}
	local.RootPath = localRoot
	if err = f.db.UpsertProject(ctx, local); err != nil {
		t.Fatal(err)
	}
	for dir, marker := range map[string]string{localRoot: "LocalOnlySymbol", f.remoteRoot: "RemoteOnlySymbol"} {
		for name, data := range map[string]string{"go.mod": "module example.test/probe\n\ngo 1.22\n", "probe.go": "package probe\nfunc Marker() int { return 7 }\nfunc " + marker + "() int { return Marker() }\n", "sample.py": "def " + marker + "():\n    return '" + marker + "'\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	emp := &core.Employee{ID: "bot_frontend", ToolCapabilities: []string{"files"}}
	task := &core.Task{ID: "cq-task", ProjectID: f.project.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "query"}
	if err := f.db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	setup, err := srv.PrepareRemoteRun(ctx, task, f.project, emp, "cq-ssh", "http://127.0.0.1:1/api/runtime")
	if err != nil {
		t.Fatal(err)
	}
	defer setup.Cleanup()
	if !strings.Contains(setup.Env["BOTSTEAM_SSH_TOOLS"], `"code_query"`) {
		t.Fatal("default SSH role has no code query")
	}
	localToken, cleanup := broker.Register(ctx, permissions.Run{RunID: "cq-local", ProjectID: local.ID, Root: localRoot, ToolCapabilities: emp.ToolCapabilities})
	defer cleanup()
	for _, tc := range []struct{ target, token, expected, other string }{{"local", localToken, "LocalOnlySymbol", "RemoteOnlySymbol"}, {"ssh", setup.Env["BOTSTEAM_RUN_TOKEN"], "RemoteOnlySymbol", "LocalOnlySymbol"}} {
		t.Run(tc.target, func(t *testing.T) {
			run, err := broker.Lookup(tc.token)
			if err != nil {
				t.Fatal(err)
			}
			call := func(q string) (int, string) {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("POST", "/api/runtime/tool", strings.NewReader(`{"name":"code_query","call_id":"fixture","args":`+q+`}`))
				srv.serveRuntime(w, r, run)
				return w.Code, w.Body.String()
			}
			allow = false
			code, msg := call(`{"operation":"go_search","args":{"query":"Marker"}}`)
			if code != 403 || !strings.Contains(msg, "denied") {
				t.Fatalf("no approval: %d %s", code, msg)
			}
			t.Run("go-batch", func(t *testing.T) {
				if os.Getenv("BOTSTEAM_REAL_GO_BATCH") != "1" {
					t.Skip("requires provisioned gopls and isolated HOME")
				}
				allow = true
				defer func() { allow = false }()
				qs := []string{`{"operation":"go_search","args":{"query":"` + tc.expected + `"}}`, `{"operation":"go_symbol_references","args":{"file":"probe.go","symbol":"Marker"}}`, `{"operation":"go_package_api","args":{"packagePaths":["example.test/probe"]}}`}
				batch := func() string { return `{"operation":"go_batch","args":{"queries":[` + strings.Join(qs, ",") + `]}}` }
				type row struct {
					Text      string
					Truncated bool
				}
				var expected []row
				start := time.Now()
				for _, q := range qs {
					code, msg := call(q)
					var r row
					if code != 200 || json.Unmarshal([]byte(msg), &r) != nil || !strings.Contains(r.Text, tc.expected) || strings.Contains(r.Text, tc.other) {
						t.Fatalf("bad single query %d: %s", code, msg)
					}
					expected = append(expected, r)
				}
				single := time.Since(start)
				check := func() []row {
					code, msg := call(batch())
					var data struct{ Results []row }
					if code != 200 || json.Unmarshal([]byte(msg), &data) != nil || len(data.Results) != len(qs) {
						t.Fatalf("bad batch %d: %s", code, msg)
					}
					return data.Results
				}
				start = time.Now()
				got := check()
				t.Logf("three single queries %s; batch %s", single, time.Since(start))
				for i := range expected {
					if got[i] != expected[i] {
						t.Fatalf("batch entry %d != single result", i)
					}
				}
				root := localRoot
				if tc.target == "ssh" {
					root = f.remoteRoot
				}
				if err := os.WriteFile(filepath.Join(root, "fresh.go"), []byte("package probe\nfunc AfterEdit"+tc.expected+"() {}\n"), 0600); err != nil {
					t.Fatal(err)
				}
				qs[0] = strings.Replace(qs[0], tc.expected, "AfterEdit"+tc.expected, 1)
				if !strings.Contains(check()[0].Text, "AfterEdit"+tc.expected) {
					t.Fatal("new batch reused an index from before the edit")
				}
			})
			t.Run("real-tools", func(t *testing.T) {
				if os.Getenv("BOTSTEAM_REAL_CODE_QUERIES") != "1" {
					t.Skip("requires isolated HOME and real upstream tools")
				}
				allow = true
				defer func() { allow = false }()
				for _, q := range []string{`{"operation":"go_symbol_references","args":{"file":"probe.go","symbol":"Marker"}}`, `{"operation":"get_symbols_overview","args":{"relative_path":"sample.py"}}`, `{"operation":"find_code","args":{"language":"python","pattern":"return $VALUE"}}`} {
					code, msg := call(q)
					var val struct{ Text string }
					if code != 200 || json.Unmarshal([]byte(msg), &val) != nil || !strings.Contains(val.Text, tc.expected) || strings.Contains(val.Text, tc.other) {
						t.Fatalf("%s: got %d %s", q, code, msg)
					}
					t.Logf("%s: matched %s", q, tc.expected)
				}
			})
		})
	}
	for _, root := range []string{localRoot, f.remoteRoot} {
		if _, err := os.Stat(filepath.Join(root, ".serena")); !os.IsNotExist(err) {
			t.Fatalf("unexpected project-local Serena state: %v", err)
		}
	}
	if _, err := setup.CleanupProof(ctx); err != nil {
		t.Fatal(err)
	}
}
