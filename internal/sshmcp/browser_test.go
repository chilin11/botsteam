package sshmcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBrowserCatalogResults(t *testing.T) {
	var tools []struct {
		Name        string
		InputSchema map[string]any
	}
	if err := json.Unmarshal(browserTools, &tools); err != nil || len(tools) != 2 || tools[0].Name != "Browser" || tools[1].Name != "BrowserPreview" {
		t.Fatalf("catalog: %v %+v", err, tools)
	}
	id := json.RawMessage(`1`)
	run := func(name, args string, value any, err error) map[string]any {
		var calls int
		out := browserCatalog{}.invoke(context.Background(), id, name, json.RawMessage(args), func(_ context.Context, got string, raw json.RawMessage) (any, error) {
			calls++
			if got != name || string(raw) != args {
				t.Fatalf("call %q %s", got, raw)
			}
			return value, err
		})
		var reply struct{ Result map[string]any }
		if json.Unmarshal(out, &reply) != nil || reply.Result == nil {
			t.Fatalf("reply %s", out)
		}
		reply.Result["calls"] = calls
		return reply.Result
	}
	image := run("Browser", `{"action":"screenshot"}`, BrowserImage{Data: "aGk=", MimeType: "image/jpeg", Meta: map[string]any{"width": 2}}, nil)
	content := image["content"].([]any)
	if image["isError"] != false || len(content) != 2 || content[0].(map[string]any)["type"] != "image" || content[0].(map[string]any)["data"] != "aGk=" || !strings.Contains(content[1].(map[string]any)["text"].(string), `"width":2`) {
		t.Fatalf("screenshot result %+v", image)
	}
	text := run("Browser", `{"action":"snapshot"}`, json.RawMessage(`{"ok":true,"snapshot_id":"s1"}`), nil)
	if text["isError"] != false || text["content"].([]any)[0].(map[string]any)["text"] != `{"ok":true,"snapshot_id":"s1"}` {
		t.Fatalf("snapshot result %+v", text)
	}
	denied := run("BrowserPreview", `{"path":"a.html"}`, nil, errors.New("permission denied by the user"))
	if denied["isError"] != true || !strings.Contains(denied["content"].([]any)[0].(map[string]any)["text"].(string), "permission denied") {
		t.Fatalf("denial %+v", denied)
	}
	huge := run("Browser", `{"action":"evaluate","expression":"x"}`, strings.Repeat("\x01", maxResponse/4), nil)
	if huge["isError"] != true || !strings.Contains(huge["content"].([]any)[0].(map[string]any)["text"].(string), "too large") {
		t.Fatalf("oversized result was relayed: %v", huge["isError"])
	}
	out := browserCatalog{}.invoke(context.Background(), id, "ssh_read", json.RawMessage(`{}`), func(context.Context, string, json.RawMessage) (any, error) {
		t.Fatal("unknown tool reached the callback")
		return nil, nil
	})
	if !strings.Contains(string(out), "Unknown Browser tool") {
		t.Fatalf("unknown tool: %s", out)
	}
}
