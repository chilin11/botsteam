package pluginkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func serve(t *testing.T, request string, tools Tools) (response, error) {
	t.Helper()
	var out bytes.Buffer
	err := Serve(strings.NewReader(request), &out, tools)
	var reply response
	if err == nil {
		decoder := json.NewDecoder(&out)
		decoder.DisallowUnknownFields() // the host decodes replies strictly
		if decodeErr := decoder.Decode(&reply); decodeErr != nil {
			t.Fatalf("reply is not strict protocol JSON: %v", decodeErr)
		}
	}
	return reply, err
}

func TestServeProtocol(t *testing.T) {
	tools := Tools{
		"echo": func(ctx Context, args json.RawMessage) (any, error) {
			return map[string]any{"workspace": ctx.Workspace, "html": "<a&b>"}, nil
		},
		"fail":  func(Context, json.RawMessage) (any, error) { return nil, errors.New("bad input") },
		"panic": func(Context, json.RawMessage) (any, error) { panic("boom") },
		"huge":  func(Context, json.RawMessage) (any, error) { return strings.Repeat("x", MaxResultBytes+1), nil },
	}
	// Unknown envelope/context fields from a newer host are tolerated.
	reply, err := serve(t, `{"protocol":1,"call_id":"c1","tool":"echo","args":{},"context":{"workspace":"/w","future":1},"extra":true}`, tools)
	if err != nil || reply.CallID != "c1" || reply.Error != "" || string(reply.Result) != `{"html":"<a&b>","workspace":"/w"}` {
		t.Fatalf("echo: %+v %s %v", reply, reply.Result, err)
	}
	for tool, want := range map[string]string{"fail": "bad input", "panic": "internal plugin error", "huge": "result exceeds 768 KiB; narrow the request", "missing": "unknown tool"} {
		reply, err := serve(t, `{"protocol":1,"call_id":"c2","tool":"`+tool+`","args":{}}`, tools)
		if err != nil || reply.Error != want || string(reply.Result) != "null" {
			t.Fatalf("%s: %+v %v", tool, reply, err)
		}
	}
	for _, request := range []string{``, `{`, `{"protocol":2,"call_id":"c","tool":"echo"}`, `{"protocol":1,"tool":"echo"}`, strings.Repeat(" ", MaxRequestBytes+1)} {
		if _, err := serve(t, request, tools); err == nil {
			t.Fatalf("accepted invalid request %.20q", request)
		}
	}
}

func TestDecodeArgsNeverEchoesValues(t *testing.T) {
	var args struct {
		Text  string `json:"text"`
		Count int    `json:"count"`
	}
	if err := DecodeArgs(json.RawMessage(`{"text":"a","count":2}`), &args); err != nil || args.Count != 2 {
		t.Fatal(err)
	}
	for input, want := range map[string]string{
		`{"text":"a","secret":"hunter2"}`: `unknown argument "secret"`,
		`{"count":"hunter2"}`:             `argument "count" has the wrong type`,
		`{"text":"a"} {"text":"b"}`:       `arguments must be one JSON object`,
		`["hunter2"]`:                     `arguments must be one JSON object matching the tool's input schema`,
	} {
		err := DecodeArgs(json.RawMessage(input), &args)
		if err == nil || err.Error() != want || strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("%s: %v", input, err)
		}
	}
}

func TestWorkspaceFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "hello")
	write("sub/b.txt", "world!")
	write("sub/deep/c.txt", "c")
	write(".env.local", "SECRET=1")
	write("node_modules/x/package.json", "{}")
	write("keys/id.pem", "key")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(outside, filepath.Join(dir, "link.txt")) == nil

	if _, err := Workspace(Context{}); err == nil {
		t.Fatal("accepted a project without a directory")
	}
	root, err := Workspace(Context{Workspace: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	if raw, err := ReadFile(root, "sub/b.txt", 16); err != nil || string(raw) != "world!" {
		t.Fatalf("read: %q %v", raw, err)
	}
	if _, err := ReadFile(root, "sub/b.txt", 3); err == nil {
		t.Fatal("size limit not enforced")
	}
	rejected := []string{"", "../outside.txt", outside, ".env.local", "keys/id.pem", "sub", "missing.txt", "sub/../../x"}
	if linked {
		rejected = append(rejected, "link.txt")
	}
	for _, name := range rejected {
		if _, err := ReadFile(root, name, 1024); err == nil {
			t.Fatalf("read %q was allowed", name)
		} else if strings.Contains(err.Error(), dir) {
			t.Fatalf("error leaks the host path: %v", err)
		}
	}

	var seen []string
	truncated, err := Walk(root, ".", 1, 100, func(rel string, size int64) error {
		seen = append(seen, rel)
		return nil
	})
	if err != nil || !truncated || strings.Join(seen, ",") != "a.txt,sub/b.txt" {
		t.Fatalf("walk depth: %v truncated=%v err=%v", seen, truncated, err)
	}
	seen = nil
	truncated, err = Walk(root, "sub", 4, 1, func(rel string, size int64) error {
		seen = append(seen, rel)
		return nil
	})
	if err != nil || !truncated || strings.Join(seen, ",") != "sub/b.txt" {
		t.Fatalf("walk entries: %v truncated=%v err=%v", seen, truncated, err)
	}
	if _, err := Walk(root, "a.txt", 4, 10, func(string, int64) error { return nil }); err == nil {
		t.Fatal("walk accepted a file as directory")
	}
	stop := errors.New("stop")
	if _, err := Walk(root, ".", 4, 10, func(string, int64) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("visit error not propagated: %v", err)
	}
}
