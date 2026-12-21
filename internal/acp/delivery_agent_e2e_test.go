package acp_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"botsteam/internal/sshmcp"
)

func longReviewDelivery() string {
	return "\n" + strings.Repeat("完整设计🙂\n", 2600) + "FINAL_CONTRACT_SENTINEL"
}

func fixtureReadReviewDelivery(socket, prompt, receipt string) error {
	if socket == "" {
		return fmt.Errorf("member knowledge tools missing")
	}
	_, source, found := strings.Cut(prompt, "Upstream deliveries (member reports, not independent verification):\n")
	var input struct {
		Deliveries []struct {
			TaskID string `json:"task_id"`
			Mode   string `json:"reply_mode"`
			Reply  string
		} `json:"dependency_deliveries"`
	}
	if !found || json.NewDecoder(strings.NewReader(source)).Decode(&input) != nil || len(input.Deliveries) != 1 || input.Deliveries[0].TaskID == "" || input.Deliveries[0].Mode != "inline" || input.Deliveries[0].Reply != receipt+longReviewDelivery() {
		return fmt.Errorf("missing or incomplete upstream reply in initial ACP input")
	}
	type obj = map[string]any
	call := func(method, name string, args obj) (json.RawMessage, error) {
		var req, resp bytes.Buffer
		params := obj{}
		if method == "tools/call" {
			params = obj{"name": name, "arguments": args}
		}
		if err := json.NewEncoder(&req).Encode(obj{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}); err != nil {
			return nil, err
		}
		if err := sshmcp.Relay(socket, &req, &resp); err != nil {
			return nil, err
		}
		var response struct{ Result, Error json.RawMessage }
		if err := json.Unmarshal(resp.Bytes(), &response); err != nil || len(response.Error) != 0 {
			return nil, fmt.Errorf("invalid MCP response: %v", err)
		}
		return response.Result, nil
	}
	list, err := call("tools/list", "", nil)
	var catalog struct{ Tools []struct{ Name string } }
	if err != nil || json.Unmarshal(list, &catalog) != nil || len(catalog.Tools) != 6 || catalog.Tools[0].Name != sshmcp.DeliveryTool {
		return fmt.Errorf("read-only endpoint must advertise only inspection tools: %v", err)
	}
	for _, denied := range []struct {
		name string
		args obj
	}{{"delegate_tasks", obj{}}, {sshmcp.DeliveryTool, obj{"task_id": "not-a-dependency"}}} {
		res, err := call("tools/call", denied.name, denied.args)
		if err != nil || !bytes.Contains(res, []byte(`"isError":true`)) {
			return fmt.Errorf("member endpoint failed to deny %s: %v", denied.name, err)
		}
	}
	// The same member server serves Pi's knowledge tools through the real engine.
	for _, allowed := range []struct {
		name string
		args obj
	}{{"memory_list", obj{"limit": 1}}, {"memory_search", obj{"query": "review checklist"}}, {"skill_list", obj{"query": "review"}}, {"task_history", obj{"query": "manifest"}}} {
		res, err := call("tools/call", allowed.name, allowed.args)
		if err != nil || bytes.Contains(res, []byte(`"isError":true`)) {
			return fmt.Errorf("member tool %s failed: %v %s", allowed.name, err, res)
		}
	}
	// A read-only review must not write memory, even through the member server.
	if res, err := call("tools/call", "memory_save", obj{"title": "note", "content": "x", "kind": "fact", "scope": "project"}); err != nil || !bytes.Contains(res, []byte(`"isError":true`)) {
		return fmt.Errorf("read-only review saved memory: %v %s", err, res)
	}
	return nil
}
