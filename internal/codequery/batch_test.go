package codequery

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestGoBatchWireAndBounds(t *testing.T) {
	root := t.TempDir()
	const q = `{"operation":"go_search","args":{"query":"Marker"}}`
	p, err := prepare(root, Request{"go_batch", json.RawMessage(`{"queries":[` + q + `,` + q + `]}`)})
	if err != nil {
		t.Fatal(err)
	}
	reply := func(id int, text string) string {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"content": []map[string]string{{"type": "text", "text": text}}}})
		return string(b) + "\n"
	}
	const init = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}` + "\n"
	var requests bytes.Buffer
	result, err := session(root, p.calls, &requests, strings.NewReader(init+reply(2, strings.Repeat("界", maxText))+reply(3, "second")))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 2 || !result.Results[0].Truncated || !utf8.ValidString(result.Results[0].Text) || len(result.Results[0].Text) > maxText/2 || result.Results[1].Text != "second" {
		t.Fatal("result order or byte limits")
	}
	if s := requests.String(); strings.Count(s, `"method":"initialize"`) != 1 || strings.Count(s, `"method":"tools/call"`) != 2 {
		t.Fatal(s)
	}
	result, err = session(root, p.calls, &requests, strings.NewReader(init+reply(2, "first")+reply(2, "stale")))
	if err == nil || len(result.Results) != 0 {
		t.Fatal("mismatched response accepted")
	}
	for _, invalid := range []string{`{"queries":[]}`, `{"queries":[` + q + `]}`, `{"queries":[` + strings.Repeat(q+`,`, 4) + q + `]}`, `{"queries":[` + q + `,{"operation":"go_batch","args":{"queries":[]}}]}`, `{"queries":[` + q + `,{"operation":"go_search","Operation":"go_search","args":{}}]}`, `{"queries":[` + q + `,{"operation":"go_search","args":{"query":"safe","query":"other"}}]}`, `{"queries":[` + q + `,{"operation":"go_symbol_references","args":{"file":"../outside.go","symbol":"X"}}]}`} {
		if _, err := prepare(root, Request{"go_batch", json.RawMessage(invalid)}); err == nil {
			t.Fatalf("accepted: %s", invalid)
		}
	}
}
