package acp

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func receiptField(n uint64, b []byte) []byte {
	p := binary.AppendUvarint(nil, n<<3|2)
	return append(binary.AppendUvarint(p, uint64(len(b))), b...)
}

const receiptCreated = "Created At: 2026-11-27T13:25:32-08:00\n"
const receiptCompleted = "Completed At: 2026-11-27T13:25:34-08:00\n"
const receiptTruncated = "The tool's output was truncated due to being too long. You can find the full output in a file at file:///tmp/output.txt.\n\nHere is a preview with the middle of the output truncated:\n"

func receiptPacket(id, output string) ([]byte, []byte) {
	meta := receiptField(4, append(receiptField(1, []byte(id)), receiptField(2, []byte("run_command"))...))
	wire := append(receiptField(5, meta), receiptField(140, receiptField(2, receiptField(1, []byte(output))))...)
	return meta, wire
}

func TestCommandReceiptsMatchOnlyLiveCallsAndKnownExitCodes(t *testing.T) {
	m := NewManager(t.TempDir())
	dir := filepath.Join(m.profileDir(), "antigravity-acp", "conversations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY,step_type INT,status INT,step_format INT, metadata BLOB,step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	b := &bridge{m: m, sessionID: "live", outW: w, tools: map[string]*toolState{}}
	out := make(chan []map[string]any, 1)
	go func() {
		var events []map[string]any
		scan := bufio.NewScanner(r)
		for scan.Scan() {
			var event map[string]any
			if json.Unmarshal(scan.Bytes(), &event) == nil {
				events = append(events, event)
			}
		}
		out <- events
	}()
	defer w.Close()
	prefix := receiptCreated + receiptCompleted
	for i, tc := range []struct {
		id, output string
		status     int
	}{
		{"old", prefix + "Command exited with code 0.", 3},
		{"ok", prefix + "Command exited with code 0.\n\nCommand output:\nprivate body", 3},
		{"bad", receiptTruncated + prefix + "Command exited with code 128.", 3},
		{"running", prefix + "Command exited with code 0.", 2},
		{"unknown", "Command output:\n" + prefix + "Command exited with code 0.", 3},
	} {
		meta, body := receiptPacket(tc.id, tc.output)
		if _, err = db.Exec(`INSERT INTO steps VALUES(?,132,?,0,?,?)`, i, tc.status, meta, body); err != nil {
			t.Fatal(err)
		}
		b.tool(true, acpToolCall{ToolCallID: tc.id, Kind: "execute", Status: "in_progress"})
	}
	b.reconcileCommands(context.Background(), 0)
	b.reconcileCommands(context.Background(), 0)
	if b.tools["running"].ended || b.tools["old"].ended || b.tools["unknown"].ended || !b.tools["ok"].ended || !b.tools["bad"].ended {
		t.Fatal("confirmed and missing receipts were not separated")
	}
	b.endTools()
	w.Close()
	got := map[string]map[string]any{}
	for _, event := range <-out {
		if event["type"] != "tool_execution_end" {
			continue
		}
		id := event["toolCallId"].(string)
		if got[id] != nil {
			t.Fatalf("duplicate end: %s", id)
		}
		got[id] = event
	}
	for id, code := range map[string]float64{"ok": 0, "bad": 128} {
		e := got[id]
		data := e["result"].(map[string]any)["structuredContent"].(map[string]any)
		if data["exit_code"] != code || e["isError"] != (code != 0) || e["outcomeUnconfirmed"] != false {
			t.Fatalf("incorrect native code for %s", id)
		}
		content := e["result"].(map[string]any)["content"].([]any)[0].(map[string]any)
		if content["text"] != "" {
			t.Fatal("fallback copied AGY private output")
		}
	}
	for _, id := range []string{"running", "old", "unknown"} {
		if got[id]["outcomeUnconfirmed"] != true || got[id]["isError"] != false {
			t.Fatalf("invented outcome for %s", id)
		}
	}
}

// bridgeEvents returns a live bridge whose emitted events are collected until
// the returned function closes the stream.
func bridgeEvents(t *testing.T, m *Manager, proc *agentProc) (*bridge, func() map[string]map[string]any) {
	t.Helper()
	b, finish := bridgeToolStream(t, m, proc)
	return b, func() map[string]map[string]any {
		ends := map[string]map[string]any{}
		for _, event := range finish() {
			if event["type"] == "tool_execution_end" {
				id := event["toolCallId"].(string)
				if ends[id] != nil {
					t.Errorf("duplicate end: %v", event)
				}
				ends[id] = event
			}
		}
		return ends
	}
}

func bridgeToolStream(t *testing.T, m *Manager, proc *agentProc) (*bridge, func() []map[string]any) {
	t.Helper()
	r, w := io.Pipe()
	b := &bridge{m: m, proc: proc, sessionID: "live", outW: w, tools: map[string]*toolState{}, active: true}
	out := make(chan []map[string]any, 1)
	go func() {
		var events []map[string]any
		scan := bufio.NewScanner(r)
		for scan.Scan() {
			var event map[string]any
			if err := json.Unmarshal(scan.Bytes(), &event); err != nil {
				t.Error(err)
			} else if event["type"] == "tool_execution_start" || event["type"] == "tool_execution_end" {
				events = append(events, event)
			}
		}
		if err := scan.Err(); err != nil {
			t.Error(err)
		}
		out <- events
	}()
	return b, func() []map[string]any { w.Close(); return <-out }
}

// ACP tool updates carry `content` as an array (message chunks as an object).
// A content-bearing completion must settle the call, not wait for turn end.
func TestToolUpdateWithContentArraySettles(t *testing.T) {
	b, done := bridgeEvents(t, NewManager(t.TempDir()), nil)
	update := func(u string) { b.update(json.RawMessage(`{"sessionId":"live","update":` + u + `}`)) }
	update(`{"sessionUpdate":"tool_call","toolCallId":"e1","kind":"edit","status":"pending","rawInput":{"path":"a.txt"}}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"e1","status":"completed","content":[{"type":"diff","path":"a.txt","oldText":"a","newText":"b"},{"type":"content","content":{"type":"text","text":"done"}}]}`)
	update(`{"sessionUpdate":"tool_call","toolCallId":"x1","kind":"execute","status":"pending","rawInput":{"command":"go test ./..."}}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"x1","status":"failed","content":[{"type":"content","content":{"type":"text","text":"FAIL"}}]}`)
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"after tools"}}`)
	if !b.tools["e1"].ended || !b.tools["x1"].ended || b.text.String() != "after tools" {
		t.Fatalf("content-bearing updates were dropped: %+v %+v %q", b.tools["e1"], b.tools["x1"], b.text.String())
	}
	b.endTools()
	ends := done()
	text := func(id string) any {
		return ends[id]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	}
	if ends["e1"]["outcomeUnconfirmed"] != false || ends["e1"]["isError"] != false || text("e1") != "Edited a.txt\ndone" {
		t.Fatalf("edit end: %v", ends["e1"])
	}
	if ends["x1"]["outcomeUnconfirmed"] != false || ends["x1"]["isError"] != true || text("x1") != "FAIL" {
		t.Fatalf("command end: %v", ends["x1"])
	}
}

func TestNativeACPCompletedFileDiffsReachOnlyThePrivateObserver(t *testing.T) {
	b, done := bridgeEvents(t, NewManager(t.TempDir()), nil)
	var receipts []string
	b.cfg.ACPFileDiff = func(path, before, after string, existed bool) string {
		if path == "src/one.txt" && !existed {
			t.Error("edit lost before state")
		}
		if path == "src/two.txt" && existed {
			t.Error("creation gained before state")
		}
		receipts = append(receipts, before+"->"+after)
		return path
	}
	update := func(s string) { b.update(json.RawMessage(`{"sessionId":"live","update":` + s + `}`)) }
	start := func(id string) {
		update(`{"sessionUpdate":"tool_call","toolCallId":"` + id + `","kind":"edit","status":"pending"}`)
	}
	start("ok")
	complete := `{"sessionUpdate":"tool_call_update","toolCallId":"ok","status":"completed","content":[{"type":"diff","path":"src/one.txt","oldText":"PRIVATE BEFORE","newText":"PRIVATE AFTER"},{"type":"diff","path":"src/two.txt","oldText":null,"newText":"PRIVATE NEW"},{"type":"diff","path":"incomplete.txt"}]}`
	update(complete)
	update(complete)
	start("bad")
	update(strings.Replace(strings.Replace(complete, `"ok"`, `"bad"`, 1), `"completed"`, `"failed"`, 1))
	start("pending")
	update(strings.Replace(strings.Replace(complete, `"ok"`, `"pending"`, 1), `"completed"`, `"in_progress"`, 1))
	b.endTools()
	ends := done()
	if !reflect.DeepEqual(receipts, []string{"PRIVATE BEFORE->PRIVATE AFTER", "->PRIVATE NEW"}) || !reflect.DeepEqual(ends["ok"]["changedPaths"], []any{"src/one.txt", "src/two.txt"}) {
		t.Fatalf("receipts=%v paths=%v", receipts, ends["ok"]["changedPaths"])
	}
	if raw, _ := json.Marshal(ends); strings.Contains(string(raw), "PRIVATE") || ends["bad"]["changedPaths"] != nil || ends["pending"]["changedPaths"] != nil {
		t.Fatalf("raw diff or unconfirmed receipt escaped: %s", raw)
	}
}

// On the receipt-capable version, a reported local command waits for its exit
// code; without a record it keeps the reported outcome, never "unconfirmed".
func TestReportedCommandWaitsForExitCode(t *testing.T) {
	m := NewManager(t.TempDir())
	dir := filepath.Join(m.profileDir(), "antigravity-acp", "conversations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY,step_type INT,status INT,step_format INT, metadata BLOB,step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	b, done := bridgeEvents(t, m, &agentProc{version: commandReceiptVersion})
	for _, id := range []string{"coded", "plain"} {
		b.tool(true, acpToolCall{ToolCallID: id, Kind: "execute", Status: "in_progress"})
		b.tool(false, acpToolCall{ToolCallID: id, Kind: "execute", Status: "completed"})
	}
	if b.tools["coded"].ended || b.tools["plain"].ended {
		t.Fatal("reported command settled before its exit code was read")
	}
	meta, body := receiptPacket("coded", receiptCreated+receiptCompleted+"Command exited with code 3.")
	if _, err = db.Exec(`INSERT INTO steps VALUES(1,132,3,0,?,?)`, meta, body); err != nil {
		t.Fatal(err)
	}
	b.reconcileCommands(context.Background(), 0)
	b.endTools()
	ends := done()
	coded := ends["coded"]
	if data, _ := coded["result"].(map[string]any)["structuredContent"].(map[string]any); data["exit_code"] != float64(3) || coded["isError"] != true || coded["outcomeUnconfirmed"] != false {
		t.Fatalf("coded: %v", coded)
	}
	plain := ends["plain"]
	if _, has := plain["result"].(map[string]any)["structuredContent"]; has || plain["isError"] != false || plain["outcomeUnconfirmed"] != false {
		t.Fatalf("plain: %v", plain)
	}
}
