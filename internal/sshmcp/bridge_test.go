package sshmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoundCatalogLoadingAndFutureNegotiation(t *testing.T) {
	for _, catalog := range []toolCatalog{Allow{Files: true, Shell: true}, coordinatorCatalog{}, coordinatorCatalog{member: true}} {
		t.Run(catalog.serverName(), func(t *testing.T) {
			seen := requestIDs{}
			init := seen.dispatch(t.Context(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2099-01-01"}}`), catalog, nil)
			var reply struct {
				Result struct {
					ProtocolVersion string
					Tools           []struct {
						Name string
						Meta map[string]any `json:"_meta"`
					}
				}
			}
			if json.Unmarshal(init, &reply) != nil || reply.Result.ProtocolVersion != "2025-11-25" {
				t.Fatalf("unsupported protocol not negotiated: %s", init)
			}
			list := seen.dispatch(t.Context(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`), catalog, nil)
			if json.Unmarshal(list, &reply) != nil || len(reply.Result.Tools) == 0 {
				t.Fatal("missing tools")
			}
			for _, tool := range reply.Result.Tools {
				if tool.Name == "" || tool.Meta["antigravity/alwaysLoad"] != true {
					t.Fatalf("missing direct loading hint for %q", tool.Name)
				}
			}
		})
	}
}

func host(t *testing.T, ctx context.Context, call toolCall) (string, func()) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket test")
	}
	path, stop, err := Host(ctx, Allow{Files: true, Shell: true}, call)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return path, stop
}
func msg(id int, method, params string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, id, method, params)
}

func dispatch(ctx context.Context, frame []byte, call toolCall) []byte {
	return make(requestIDs).dispatch(ctx, frame, Allow{Files: true, Shell: true}, call)
}

const readParams = `{"name":"ssh_read","arguments":{"path":"doc/file"}}`

func exchange(t *testing.T, path string, frames ...string) []json.RawMessage {
	t.Helper()
	var out bytes.Buffer
	if err := Relay(path, strings.NewReader(strings.Join(frames, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var res []json.RawMessage
	s := scanner(&out, maxResponse)
	for s.Scan() {
		if !json.Valid(s.Bytes()) {
			t.Fatalf("non-JSON response: %q", s.Text())
		}
		res = append(res, bytes.Clone(s.Bytes()))
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return res
}
func payload(t *testing.T, b []byte, failed bool) string {
	t.Helper()
	var r struct {
		Result struct {
			Failed  *bool `json:"isError"`
			Content []struct{ Type, Text string }
		}
	}
	if err := json.Unmarshal(b, &r); err != nil || r.Result.Failed == nil || *r.Result.Failed != failed || len(r.Result.Content) != 1 || r.Result.Content[0].Type != "text" {
		t.Fatalf("bad tool response: %.200s", b)
	}
	return r.Result.Content[0].Text
}

func TestProtocolAndRunScope(t *testing.T) {
	var calls atomic.Int32
	a, stop := host(t, t.Context(), func(ctx context.Context, name string, raw json.RawMessage) (any, error) {
		calls.Add(1)
		var in Request
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
		path := in.Path
		switch {
		case name == "ssh_read" && path == "doc/file":
			return object{"content": "hello\nworld", "version": "v1"}, nil
		case name == "ssh_list" && path == ".":
			return []struct {
				Name string `json:"name"`
			}{{"doc"}}, nil
		}
		return nil, errors.New("wrong request")
	})
	b, _ := host(t, t.Context(), func(context.Context, string, json.RawMessage) (any, error) {
		return object{"content": "other workspace", "version": "v2"}, nil
	})
	if a == b {
		t.Fatal("shared endpoint")
	}
	for name, want := range map[string]os.FileMode{filepath.Dir(a): 0700, a: 0600} {
		st, err := os.Stat(name)
		if err != nil || st.Mode().Perm() != want {
			t.Fatalf("%s: %v %v", name, st, err)
		}
	}
	res := exchange(t, a, msg(1, "initialize", `{"protocolVersion":"2025-03-26","clientInfo":{"name":"test"}}`), `{"jsonrpc":"2.0","method":"notifications/initialized"}`, msg(2, "tools/list", "{}"), msg(3, "tools/call", `{"name":"ssh_list"}`), msg(4, "tools/call", readParams))
	if len(res) != 4 {
		t.Fatal(len(res))
	}
	var init struct {
		ID     int
		Result struct {
			ProtocolVersion string
			Capabilities    map[string]any
		}
	}
	json.Unmarshal(res[0], &init)
	if init.ID != 1 || init.Result.ProtocolVersion != "2025-03-26" || init.Result.Capabilities["tools"] == nil {
		t.Fatal(string(res[0]))
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations struct {
					ReadOnlyHint *bool `json:"readOnlyHint"`
				}
				InputSchema struct {
					AdditionalProperties *bool
					Required             []string
					Properties           map[string]any
				}
			}
		}
	}
	json.Unmarshal(res[1], &list)
	tools := list.Result.Tools
	want := map[string]bool{"ssh_list": true, "ssh_read": true, "ssh_grep": true, "ssh_find": true, "ssh_write": false, "ssh_edit": false, "ssh_command": false}
	if len(tools) != len(want) {
		t.Fatal(string(res[1]))
	}
	for _, tool := range tools {
		readonly, ok := want[tool.Name]
		delete(want, tool.Name)
		schema := tool.InputSchema
		if !ok || tool.Annotations.ReadOnlyHint == nil || *tool.Annotations.ReadOnlyHint != readonly || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			t.Fatal(string(res[1]))
		}
	}
	if got := payload(t, res[2], false); got != `[{"name":"doc"}]` {
		t.Fatal(got)
	}
	if got := payload(t, res[3], false); got != `{"content":"hello\nworld","version":"v1"}` {
		t.Fatal(got)
	}
	if got := payload(t, exchange(t, b, msg(4, "tools/call", readParams))[0], false); got != `{"content":"other workspace","version":"v2"}` {
		t.Fatal(got)
	}
	stop()
	stop()
	if _, err := os.Stat(filepath.Dir(a)); !os.IsNotExist(err) {
		t.Fatalf("socket directory remains: %v", err)
	}
	if err := Relay(a, strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("stale endpoint usable")
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected execution count", calls.Load())
	}
}

func TestRejectOverridesAndProtectedPaths(t *testing.T) {
	fn := func(context.Context, string, json.RawMessage) (any, error) {
		t.Fatal("rejected request executed")
		return nil, nil
	}
	cases := []string{`{"name":"ssh_write"}`, `{"name":"ssh_read"}`, `{"name":"ssh_list","host":"other"}`, `{"name":"ssh_list","arguments":{"host":"other"}}`, `{"name":"ssh_list","arguments":{"Root":"/"}}`, `{"name":"ssh_list","arguments":{"path":".","path":"ok"}}`, `{"name":"ssh_list","name":"ssh_read"}`, `{"name":"ssh_list","arguments":null}`, `{"name":"ssh_list","arguments":{"path":123}}`}
	for _, path := range []string{"", ".", "../outside", "x/../y", "a//b", "/etc/passwd", "~/a", `C:\\secret`, ".GiT/config", "nested/.ssh/config", ".botsteam/x", ".env.local", "x/credentials.json", "a/key.pem", "x/\x00y", "Library/Application Support/BotsTeam/auth"} {
		p, _ := json.Marshal(object{"name": "ssh_read", "arguments": object{"path": path}})
		cases = append(cases, string(p))
	}
	for _, p := range cases {
		payload(t, dispatch(t.Context(), []byte(msg(1, "tools/call", p)), fn), true)
	}
	if got := dispatch(t.Context(), []byte(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"ssh_list"}}`), fn); got != nil {
		t.Fatal("notification got a response")
	}
	for _, line := range []string{"{", msg(1, "shell", "{}"), `{"jsonrpc":"2.0","id":{},"method":"tools/call"}`} {
		r := dispatch(t.Context(), []byte(line), fn)
		if !bytes.Contains(r, []byte(`"error":`)) {
			t.Fatal(string(r))
		}
	}
}

type dangerous struct{}

func (dangerous) MarshalJSON() ([]byte, error) { panic("custom encoder must not run") }
func TestBoundedResultsAndFailures(t *testing.T) {
	cycle := map[string]any{}
	cycle["self"] = cycle
	for _, tc := range []struct {
		params string
		value  any
		err    error
	}{{readParams, strings.Repeat("x", maxPayload+1), nil}, {readParams, strings.Repeat("\x01", maxPayload), nil}, {`{"name":"ssh_list"}`, make([]string, maxPayload), nil}, {readParams, dangerous{}, nil}, {readParams, cycle, nil}, {readParams, "partial-data", errors.New("private-error-detail")}} {
		r := dispatch(t.Context(), []byte(msg(1, "tools/call", tc.params)), func(context.Context, string, json.RawMessage) (any, error) { return tc.value, tc.err })
		text := payload(t, r, true)
		if len(r) > maxResponse || strings.Contains(text, "private-error") || strings.Contains(text, "partial-data") {
			t.Fatalf("leaked or oversized error: %.100s", r)
		}
	}
}
func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("deadline waiting for cleanup")
	}
}
func TestDisconnectAndCancelJoinCallbacks(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(fmt.Sprint("disconnect=", disconnect), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := make(chan struct{})
			finished := make(chan struct{})
			socket, stop := host(t, ctx, func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
				close(started)
				defer close(finished)
				<-ctx.Done()
				return nil, ctx.Err()
			})
			c, err := net.Dial("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err := fmt.Fprintln(c, msg(1, "tools/call", readParams)); err != nil {
				t.Fatal(err)
			}
			await(t, started)
			if disconnect {
				c.Close()
			} else {
				cancel()
			}
			await(t, finished)
			stop()
			if _, err := os.Stat(filepath.Dir(socket)); !os.IsNotExist(err) {
				t.Fatal(err)
			}
		})
	}
}
func TestIdleRelayStopsAndOversizeFramesFail(t *testing.T) {
	socket, stop := host(t, t.Context(), func(context.Context, string, json.RawMessage) (any, error) { return nil, nil })
	if err := Relay(socket, strings.NewReader(strings.Repeat("x", maxRequest+1)), io.Discard); err == nil {
		t.Fatal("oversized stdin accepted")
	}
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintln(c, strings.Repeat("x", maxRequest+1))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("oversized socket input accepted")
	} else if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	defer w.Close()
	done := make(chan struct{})
	go func() { defer close(done); _ = Relay(socket, r, io.Discard) }()
	if _, err := fmt.Fprintln(w, msg(1, "ping", "{}")); err != nil {
		t.Fatal(err)
	}
	stop()
	await(t, done)
	if err := Relay("127.0.0.1:22", strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("TCP accepted")
	}
}
