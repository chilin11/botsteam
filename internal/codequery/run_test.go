package codequery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The test binary doubles as an actual stdio server, with no test-only env
// exception in the production launcher and no shell or network dependency.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "mcp":
			os.Exit(fakeServer())
		case "child-marker":
			time.Sleep(500 * time.Millisecond)
			_ = os.WriteFile("escaped", []byte("child survived"), 0600)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}
func fakeServer() int {
	fmt.Fprintln(os.Stderr, "secret-stderr")
	root, _ := os.Getwd()
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(entry) || within(root, entry) {
			return 3
		}
	}
	for _, k := range []string{"BOTSTEAM_RUN_TOKEN", "PYTHONPATH", "NODE_OPTIONS", "AST_GREP_PATH"} {
		if os.Getenv(k) != "" {
			return 4
		}
	}
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	get := func() args {
		var m args
		if e := dec.Decode(&m); e != nil {
			panic(e)
		}
		return m
	}
	send := func(m args) {
		m["jsonrpc"] = "2.0"
		if e := enc.Encode(m); e != nil {
			panic(e)
		}
	}
	init := get()
	if init["method"] != "initialize" || init["params"].(map[string]any)["protocolVersion"] != protocolVersion {
		return 5
	}
	send(args{"id": "root-check", "method": "roots/list"})
	rootReply := get()
	uri := rootReply["result"].(map[string]any)["roots"].([]any)[0].(map[string]any)["uri"]
	if rootReply["id"] != "root-check" || uri != rootURI(root) {
		return 6
	}
	send(args{"id": init["id"], "result": args{"protocolVersion": protocolVersion}})
	if get()["method"] != "notifications/initialized" {
		return 7
	}
	call := get()
	params := call["params"].(map[string]any)
	if call["method"] != "tools/call" || params["name"] != "go_search" {
		return 8
	}
	q := params["arguments"].(map[string]any)["query"].(string)
	out := args{}
	switch q {
	case "tool-error":
		out["isError"] = true
		q = "secret-tool-error"
	case "rpc-error":
		send(args{"id": call["id"], "error": args{"code": -32000, "message": "secret-rpc-error"}})
		return 0
	case "big":
		q = strings.Repeat("界", maxText)
	case "flood":
		fmt.Print(strings.Repeat("x", maxWire+2))
		return 0
	case "tree-success", "tree-wait":
		cmd := exec.Command(os.Args[0], "child-marker")
		if q == "tree-success" && (runtime.GOOS == "darwin" || runtime.GOOS == "linux") {
			configureProcess(cmd)
		} // Serena starts detached LSP groups.
		if cmd.Start() != nil {
			return 9
		}
		if e := os.WriteFile("started", []byte("started"), 0600); e != nil {
			return 10
		}
		if q == "tree-wait" {
			time.Sleep(time.Minute)
		}
	}
	out["content"] = []args{{"type": "text", "text": q}}
	send(args{"id": call["id"], "result": out})
	time.Sleep(time.Minute)
	return 0
}
func setupFake(t *testing.T) string {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	bin := t.TempDir()
	name := "gopls"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(bin, name)
	if os.Link(exe, target) != nil {
		f, e := os.Open(exe)
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		dst, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			t.Fatal(e)
		}
		_, e = io.Copy(dst, f)
		dst.Close()
		if e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(root, name), []byte("not an executable server"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", strings.Join([]string{".", root, "relative", bin}, string(os.PathListSeparator)))
	for _, k := range []string{"BOTSTEAM_RUN_TOKEN", "PYTHONPATH", "NODE_OPTIONS", "AST_GREP_PATH"} {
		t.Setenv(k, "secret-supervisor-value")
	}
	return root
}
func query(q string) Request { b, _ := json.Marshal(args{"query": q}); return Request{"go_search", b} }
func TestOneShot(t *testing.T) {
	root := setupFake(t)
	for _, q := range []string{"ok", "tool-error", "rpc-error", "big", "flood"} {
		t.Run(q, func(t *testing.T) {
			r, e := Run(context.Background(), root, query(q))
			switch q {
			case "ok":
				if e != nil || r.Text != q {
					t.Fatalf("%+v %v", r, e)
				}
			case "big":
				if e != nil || !r.Truncated || len(r.Text) > maxText || !utf8.ValidString(r.Text) {
					t.Fatalf("bad truncation: %d, %v", len(r.Text), e)
				}
			default:
				if e == nil || strings.Contains(e.Error(), "secret") || r.Text != "" {
					t.Fatalf("unsanitized/missing error: %+v %v", r, e)
				}
			}
		})
	}
}
func TestTreeCleanup(t *testing.T) {
	for _, mode := range []string{"tree-success", "tree-wait"} {
		t.Run(mode, func(t *testing.T) {
			root := setupFake(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, e := Run(ctx, root, query(mode)); done <- e }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, e := os.Stat(filepath.Join(root, "started")); e == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("helper failed to start")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if mode == "tree-wait" {
				cancel()
			}
			select {
			case e := <-done:
				if mode == "tree-wait" && !errors.Is(e, context.Canceled) || mode == "tree-success" && e != nil {
					t.Fatal(e)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Run did not stop")
			}
			time.Sleep(650 * time.Millisecond)
			if _, e := os.Stat(filepath.Join(root, "escaped")); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("descendant survived")
			}
		})
	}
}
func TestRejectArguments(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test/p\n"), 0600); e != nil {
		t.Fatal(e)
	}
	outside := t.TempDir()
	_ = os.Symlink(outside, filepath.Join(root, "link"))
	for _, tc := range []struct{ op, raw string }{
		{"go_search", `{"query":"x","scopeFiles":[]}`}, {"go_search", `{"query":"x","dir":"."}`}, {"go_search", `{"query":null}`}, {"go_search", `{"query":"x","query":"y"}`}, {"go_search", `{"query":"x"} {}`}, {"go_search", `[]`}, {"go_search", `{"query":"` + strings.Repeat("x", maxInput) + `"}`}, {"go_workspace", `{}`}, {"go_symbol_references", `{"file":"../file.go","symbol":"A"}`}, {"go_symbol_references", `{"file":"go.mod","symbol":"A()"}`}, {"go_package_api", `{"packagePaths":["net/http"]}`}, {"go_package_api", `{"packagePaths":["example.test/p/../outside"]}`}, {"find_symbol", `{"name_path_pattern":"x","relative_path":"link"}`}, {"find_symbol", `{"name_path_pattern":"x","depth":5}`}, {"find_symbol", `{"name_path_pattern":"x","include_body":1}`}, {"find_symbol", `{"name_path_pattern":"x","include_kinds":[27]}`}, {"find_referencing_symbols", `{"name_path":"x"}`}, {"get_symbols_overview", `{"relative_path":"/etc/passwd"}`}, {"find_code", `{"pattern":"x","project_folder":"."}`}, {"find_code_by_rule", `{"yaml":"x","max_results":0}`}, {"find_code", `{"pattern":"x","output_format":"shell"}`},
	} {
		if _, e := prepare(root, Request{tc.op, json.RawMessage(tc.raw)}); e == nil {
			t.Errorf("accepted %.120s %.120s", tc.op, tc.raw)
		}
	}
	if _, e := findExecutable(root, nil, "gopls"); e == nil || !strings.Contains(e.Error(), "install") {
		t.Fatal(e)
	}
}
