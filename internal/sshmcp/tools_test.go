package sshmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func toolFrame(id int, name, args string) string {
	return msg(id, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args))
}
func TestNativeToolArgumentsAndFailures(t *testing.T) {
	for _, tc := range []struct {
		name, args string
		want       Request
	}{
		{"ssh_read", `{"path":"a.txt"}`, Request{Path: "a.txt"}}, {"ssh_list", `{}`, Request{Path: "."}},
		{"ssh_write", `{"expected_version":"missing","path":"a.txt","content":""}`, Request{ExpectedVersion: "missing", Path: "a.txt"}},
		{"ssh_edit", `{"content":"new\n","path":"a.txt","expected_version":"v1"}`, Request{Path: "a.txt", Content: "new\n", ExpectedVersion: "v1"}},
		{"ssh_command", `{"command":"mock request","timeout":21600,"sudo":true}`, Request{Command: "mock request", Timeout: 21600, Sudo: true}},
		{"ssh_find", `{"pattern":"*.go"}`, Request{Path: ".", Pattern: "*.go"}},
		{"ssh_grep", `{"pattern":"test[","path":"src","literal":true}`, Request{Path: "src", Pattern: "test[", Literal: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, denied := range []bool{false, true} {
				calls := 0
				frame := toolFrame(1, tc.name, tc.args)
				r := dispatch(t.Context(), []byte(frame), func(ctx context.Context, name string, raw json.RawMessage) (any, error) {
					calls++
					var got Request
					if err := json.Unmarshal(raw, &got); err != nil || got != tc.want || name != tc.name {
						t.Fatalf("invalid forwarded arguments %s: %v", raw, err)
					}
					if denied {
						return nil, errors.New("private denial")
					}
					if name == "ssh_read" {
						return object{"content": "data", "version": "v1"}, nil
					}
					return object{"ok": true}, nil
				})
				p := payload(t, r, denied)
				if calls != 1 || strings.Contains(p, "private denial") {
					t.Fatal(calls, p)
				}
			}
		})
	}
}

func TestRejectMalformedAndRepeatedMutation(t *testing.T) {
	cases := []struct{ tool, args string }{
		{"ssh_shell", `{"command":"mock"}`}, {"ssh_write", `{"path":"a","content":"x"}`}, {"ssh_edit", `{"path":"a","content":null,"expected_version":"missing"}`}, {"ssh_edit", `{"path":"a","content":"x","expected_version":""}`}, {"ssh_write", `{"path":".git/config","content":"x","expected_version":"missing"}`},
		{"ssh_command", `{"command":"mock","timeout":0}`}, {"ssh_command", `{"command":"mock","timeout":21601}`}, {"ssh_command", `{"command":"mock","timeout":1.1}`}, {"ssh_command", `{"command":"mock","sudo":"true"}`}, {"ssh_command", `{"command":"mock","call_id":"chosen"}`}, {"ssh_command", `{"command":"mock","command":"another"}`},
		{"ssh_grep", `{"pattern":"x","path":" .git"}`}, {"ssh_find", `{"pattern":"*","literal":true}`}, {"ssh_find", `{"pattern":[]}`}, {"ssh_read", `{"path":"x","access":"write"}`},
		{"ssh_command", fmt.Sprintf(`{"command":%q}`, strings.Repeat("x", maxCommandBytes+1))}, {"ssh_edit", fmt.Sprintf(`{"path":"a","expected_version":"v","content":%q}`, strings.Repeat("x", maxFileBytes+1))}, {"ssh_find", fmt.Sprintf(`{"pattern":%q}`, strings.Repeat("p", maxPatternBytes+1))},
	}
	never := func(context.Context, string, json.RawMessage) (any, error) {
		t.Fatal("callback on invalid request")
		return nil, nil
	}
	for _, tc := range cases {
		payload(t, dispatch(t.Context(), []byte(toolFrame(1, tc.tool, tc.args)), never), true)
	}
	payload(t, dispatch(t.Context(), []byte(msg(1, "tools/call", `{"name":"ssh_command","arguments":{"command":"mock"},"_meta":"sudo"}`)), never), true)
	// agy attaches its own metadata; it is ignored and can never add authority.
	var forwarded json.RawMessage
	agyMeta := `{"name":"ssh_command","arguments":{"command":"mock"},"_meta":{"antigravity.google/conversation_id":"c","progressToken":"p:2","access":"sudo","sudo":true}}`
	payload(t, dispatch(t.Context(), []byte(msg(1, "tools/call", agyMeta)), func(_ context.Context, name string, args json.RawMessage) (any, error) {
		forwarded = args
		return "ok", nil
	}), false)
	if string(forwarded) != `{"command":"mock"}` {
		t.Fatalf("metadata changed forwarded arguments: %s", forwarded)
	}
	var calls atomic.Int32
	socket, _ := host(t, t.Context(), func(context.Context, string, json.RawMessage) (any, error) { calls.Add(1); return "ok", nil })
	frame := toolFrame(1, "ssh_command", `{"command":"mock"}`)
	res := exchange(t, socket, frame, frame)
	if len(res) != 2 || payload(t, res[0], false) != "ok" || !strings.Contains(string(res[1]), `"error"`) || calls.Load() != 1 {
		t.Fatal("duplicate executed or replayed", calls.Load())
	}
}

func TestNativePayloadLimitsOverRelay(t *testing.T) {
	// Each input '<' costs six bytes in JSON and seven inside an MCP text block.
	content := strings.Repeat("<", maxFileBytes)
	output := strings.Repeat("\x01", 128<<10)
	socket, _ := host(t, t.Context(), func(_ context.Context, name string, raw json.RawMessage) (any, error) {
		switch name {
		case "ssh_read":
			return object{"content": content, "version": "v"}, nil
		case "ssh_write":
			var req Request
			if json.Unmarshal(raw, &req) != nil || req.Content != content || req.ExpectedVersion != "missing" {
				return nil, errors.New("incomplete write")
			}
			return "created", nil
		case "ssh_command":
			return object{"output": output, "exit_code": 0}, nil
		}
		return nil, errors.New("unexpected callback")
	})
	args, _ := json.Marshal(object{"path": "file", "expected_version": "missing", "content": content})
	res := exchange(t, socket, toolFrame(1, "ssh_write", string(args)), msg(2, "tools/call", readParams), toolFrame(3, "ssh_command", `{"command":"mock"}`))
	if len(res) != 3 || payload(t, res[0], false) != "created" {
		t.Fatal("incomplete exchange")
	}
	for i, want := range []object{{"content": content, "version": "v"}, {"output": output, "exit_code": float64(0)}} {
		var got object
		if err := json.Unmarshal([]byte(payload(t, res[i+1], false)), &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal("incomplete native payload", err)
		}
	}
}

func TestCannotEditFromPartialRead(t *testing.T) {
	for _, snapshot := range []object{{"content": "partial", "version": "v1", "truncated": true}, {"version": "v1"}, {"content": "text"}, {"content": strings.Repeat("a", maxFileBytes+1), "version": "v1"}} {
		response := dispatch(t.Context(), []byte(msg(1, "tools/call", readParams)), func(context.Context, string, json.RawMessage) (any, error) { return snapshot, nil })
		payload(t, response, true)
	}
}

func TestCommandExitStatusPreservesOutput(t *testing.T) {
	for _, code := range []int{0, 7} {
		frame := []byte(toolFrame(1, "ssh_command", `{"command":"mock"}`))
		res := dispatch(t.Context(), frame, func(context.Context, string, json.RawMessage) (any, error) {
			return object{"exit_code": code, "output": "native output"}, nil
		})
		var got object
		if err := json.Unmarshal([]byte(payload(t, res, code != 0)), &got); err != nil || got["exit_code"] != float64(code) || got["output"] != "native output" {
			t.Fatalf("exit %d lost result: %s", code, res)
		}
	}
}

func TestReadOnlyAllowListHidesAndRejectsMutations(t *testing.T) {
	allow := Allow{Files: true, Shell: true, ReadOnly: true}
	var names []string
	for _, tool := range advertisedTools(allow) {
		names = append(names, tool["name"].(string))
	}
	for _, want := range []string{"ssh_list", "ssh_read", "ssh_grep", "ssh_find"} {
		if !allow.permits(want) {
			t.Fatalf("read-only allow rejected %s", want)
		}
	}
	for _, blocked := range []string{"ssh_write", "ssh_edit", "ssh_command"} {
		if allow.permits(blocked) {
			t.Fatalf("read-only allow permitted %s", blocked)
		}
		for _, advertised := range names {
			if advertised == blocked {
				t.Fatalf("read-only allow advertised %s", blocked)
			}
		}
	}
	if len(names) != 4 {
		t.Fatalf("advertised %v, want 4 read-only SSH tools", names)
	}
}
