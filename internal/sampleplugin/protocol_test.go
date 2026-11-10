package sampleplugin

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestTools(t *testing.T) {
	cases := []struct{ tool, args, want string }{
		{"text_stats", `{"text":"你好 world\n"}`, `{"bytes":13,"characters":9,"words":2,"lines":1}`},
		{"text_stats", `{"text":""}`, `{"bytes":0,"characters":0,"words":0,"lines":0}`},
		{"json_format", `{"text":"{\"n\":9007199254740993,\"a\":1e99}","indent":0}`, `{"valid":true,"text":"{\"n\":9007199254740993,\"a\":1e99}"}`},
	}
	for _, c := range cases {
		value, err := Execute(c.tool, json.RawMessage(c.args))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(value)
		if string(raw) != c.want {
			t.Fatalf("%s: %s != %s", c.tool, raw, c.want)
		}
	}
	for _, args := range []string{`{}`, `null`, `{"text":3}`, `{"text":"private secret", "extra":true}`, `{"text":"{}", "indent":9}`, `{"text":"{}", "indent":1.5}`, `{"text":"private secret, invalid json"}`, `{"text":""} {}`} {
		if _, err := Execute("json_format", json.RawMessage(args)); err == nil || strings.Contains(err.Error(), "private secret") {
			t.Fatalf("unsafe success/error for %s: %v", args, err)
		}
	}
	raw, _ := json.Marshal(map[string]any{"text": strings.Repeat("x", MaxTextBytes+1)})
	if _, err := Execute("text_stats", raw); err == nil {
		t.Fatal("oversized text accepted")
	}
}

func TestNativeIdentityAndToolIsolation(t *testing.T) {
	for _, kind := range []string{"text", "json"} {
		tool := "stats"
		args := `{"text":"one two"}`
		if kind == "json" {
			tool = "format"
			args = `{"text":"{}"}`
		}
		input := `{"protocol":1,"call_id":"call-1","tool":"` + tool + `","args":` + args + `,"context":{"workspace":"/not-read"}}`
		var out bytes.Buffer
		if err := Native(strings.NewReader(input), &out, kind); err != nil {
			t.Fatal(err)
		}
		var reply map[string]any
		if json.Unmarshal(out.Bytes(), &reply) != nil || reply["call_id"] != "call-1" || reply["error"] != nil || reply["result"] == nil {
			t.Fatal(out.String())
		}
	}
	var out bytes.Buffer
	if err := Native(strings.NewReader(`{"protocol":1,"call_id":"c","tool":"format","args":{"text":"{}"}}`), &out, "text"); err != nil || !strings.Contains(out.String(), "unknown tool") {
		t.Fatal(err, out.String())
	}
	for _, raw := range []string{`null`, `{"protocol":2,"call_id":"c"}`, `{"protocol":1,"call_id":"c"} {}`, strings.Repeat("x", MaxMessageBytes+1)} {
		if Native(strings.NewReader(raw), &out, "text") == nil {
			t.Fatal("invalid native request accepted")
		}
	}
}

func TestMCPHandshakeAndCalls(t *testing.T) {
	for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25", "future"} {
		input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + version + `","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":"list","method":"tools/list","params":{}}` + "\n" +
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"text_stats","arguments":{"text":"a b"}}}` + "\n" +
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"json_format","arguments":{"text":"bad SECRET"}}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3}}` + "\n" +
			`{"jsonrpc":"2.0","id":5,"method":"ping"}` + "\n"
		var output bytes.Buffer
		if err := MCP(strings.NewReader(input), &output); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(output.String()), "\n")
		if len(lines) != 5 {
			t.Fatal(output.String())
		}
		var init, list, call, failed map[string]any
		json.Unmarshal([]byte(lines[0]), &init)
		json.Unmarshal([]byte(lines[1]), &list)
		json.Unmarshal([]byte(lines[2]), &call)
		json.Unmarshal([]byte(lines[3]), &failed)
		want := version
		if version == "future" {
			want = "2025-06-18"
		}
		if init["result"].(map[string]any)["protocolVersion"] != want {
			t.Fatal(init)
		}
		if list["id"] != "list" || len(list["result"].(map[string]any)["tools"].([]any)) != 2 {
			t.Fatal(list)
		}
		if !strings.Contains(lines[2], `\"words\":2`) || call["error"] != nil {
			t.Fatal(call)
		}
		if failed["result"].(map[string]any)["isError"] != true || strings.Contains(output.String(), "SECRET") {
			t.Fatal(failed)
		}
	}
}

func TestMCPProtocolErrorsAndBounds(t *testing.T) {
	input := "{broken\n" + `{"jsonrpc":"1.0","id":2,"method":"ping"}` + "\n" + `{"jsonrpc":"2.0","id":3,"method":"unknown"}` + "\n" + `{"jsonrpc":"2.0","id":4,"method":"tools/list"}` + "\n"
	var out bytes.Buffer
	if err := MCP(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"-32700", "-32600", "-32601"} {
		if !strings.Contains(out.String(), code) {
			t.Fatal(out.String())
		}
	}
	if MCP(strings.NewReader(strings.Repeat("x", MaxMessageBytes+1)), &out) == nil {
		t.Fatal("oversized MCP message accepted")
	}
}
