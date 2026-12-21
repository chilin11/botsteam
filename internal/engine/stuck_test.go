package engine

import (
	"context"
	"fmt"
	"testing"

	"botsteam/internal/piruntime"
)

func stuckStart(d *StuckDetector, id, tool, args string) {
	b := []byte(fmt.Sprintf(`{"type":"tool_execution_start","toolCallId":%q,"toolName":%q,"args":%s}`, id, tool, args))
	d.toolEvent("tool_execution_start", b, toolEventPayload(b))
}
func stuckEnd(d *StuckDetector, id, tool string, fail bool, extra string) *stuckNotice {
	b := []byte(fmt.Sprintf(`{"type":"tool_execution_end","toolCallId":%q,"toolName":%q,"isError":%t,"result":{"content":[{"type":"text","text":"PRIVATE"}]%s}}`, id, tool, fail, extra))
	return d.toolEvent("tool_execution_end", b, toolEventPayload(b))
}
func TestStuckSignaturesAndConsumption(t *testing.T) {
	for _, fail := range []bool{false, true} {
		d := newStuckDetector()
		limit := 4
		if fail {
			limit = 3
		}
		call := func(i int) *stuckNotice {
			args := []string{`{"path":"a","offset":1}`, `{"offset":1,"path":"a"}`}
			id := fmt.Sprint(i)
			stuckStart(d, id, "read", args[i%2])
			return stuckEnd(d, id, "read", fail, "")
		}
		for i := 1; i <= 20; i++ {
			if (call(i) != nil) != (i == limit) {
				t.Fatalf("threshold %d: %d", limit, i)
			}
		}
		if len(d.history) != 12 || d.confirm(d.wire+" ") != nil || newStuckDetector().confirm(d.wire) != nil {
			t.Fatal("invalid receipt/window")
		}
		stuckStart(d, "early", "read", `{"path":"a","offset":1}`)
		if d.confirm(d.wire) == nil || d.confirm(d.wire) != nil {
			t.Fatal("receipt was not unique")
		}
		stuckEnd(d, "early", "read", fail, "")
		call(21)
		select {
		case <-d.detected:
			t.Fatal("counted pre-confirmation call")
		default:
		}
		call(22)
		select {
		case <-d.detected:
		default:
			t.Fatal("did not stop after two further calls")
		}
	}
}
func TestStuckPollingPagingAndProgress(t *testing.T) {
	for _, key := range []string{"offset", "limit", "page", "reply_offset", "cursor"} {
		d := newStuckDetector()
		for i := 0; i < 10; i++ {
			id := fmt.Sprint(i)
			stuckStart(d, id, "task_result", fmt.Sprintf(`{"%s":%d}`, key, i))
			if stuckEnd(d, id, "task_result", false, "") != nil {
				t.Fatal(key)
			}
		}
	}
	for _, tool := range []string{"task_wait", "preview_service", "ask_user", "command_status", "bash", "powershell", "read"} {
		d := newStuckDetector()
		for i := 0; i < 10; i++ {
			id := fmt.Sprint(i)
			stuckStart(d, id, tool, `{"action":"status"}`)
			extra := ""
			if tool == "read" {
				extra = `,"details":{"truncation":{"truncated":true}}`
			}
			if stuckEnd(d, id, tool, tool != "bash" && tool != "powershell", extra) != nil {
				t.Fatal(tool)
			}
		}
	}
	d := newStuckDetector()
	for i := 0; i < 10; i++ {
		if i%3 == 0 {
			d.reset()
		}
		id := fmt.Sprint(i)
		stuckStart(d, id, "read", "{}")
		if stuckEnd(d, id, "read", false, "") != nil {
			t.Fatal("ignored correction")
		}
	}
	for i := 0; i < 100; i++ {
		stuckStart(d, fmt.Sprint(i), "read", "{}")
	}
	if len(d.pending) > stuckPending {
		t.Fatal("unbounded pending")
	}
}
func TestStuckPublishedEdits(t *testing.T) {
	d := newStuckDetector()
	e := &Engine{jobs: map[string]*job{"t": {ctx: context.Background(), runID: "r", stuck: d}}, activeRuns: map[string]*piruntime.Client{"t": {}}}
	write := func(id, run, path, a, b string, exists bool) *stuckNotice {
		e.ObservePublishedEdit("t", run, id, path, a, b, exists)
		stuckStart(d, id, "edit", fmt.Sprintf(`{"path":%q}`, path))
		return stuckEnd(d, id, "edit", false, "")
	}
	for _, p := range []string{".npmrc", "x"} {
		run := "r"
		if p == "x" {
			run = "old"
		}
		write(p+"1", run, p, "a", "b", true)
		if write(p+"2", run, p, "b", "a", true) != nil {
			t.Fatal(p)
		}
	}
	write("new", "r", "x", "a", "b", false)
	if write("back", "r", "x", "b", "a", true) != nil {
		t.Fatal("missing preimage")
	}
	d.reset()
	write("1", "r", "x", "a", "b", true)
	write("2", "r", "y", "a", "b", true)
	write("3", "r", "z", "a", "b", true)
	if n := write("4", "r", "x", "b", "a", true); n == nil || n.Rule != "write_ping_pong" {
		t.Fatal(n)
	}
	d.confirm(d.wire)
	write("5", "r", "x", "a", "b", true)
	write("6", "r", "x", "b", "a", true)
	select {
	case <-d.detected:
	default:
		t.Fatal("ping pong not detected")
	}
}

func TestStuckRejectsAmbiguousEvidence(t *testing.T) {
	for _, mode := range []string{"duplicate", "overlap", "unconfirmed", "missing", "changing"} {
		t.Run(mode, func(t *testing.T) {
			d := newStuckDetector()
			for i := 0; i < 10; i++ {
				id := fmt.Sprint(i)
				if mode == "duplicate" {
					id = "same"
				}
				if mode != "missing" {
					stuckStart(d, id, "read", "{}")
				}
				if mode == "overlap" {
					stuckStart(d, id+"b", "read", "{}")
					stuckEnd(d, id+"b", "read", false, "")
				}
				extra := ""
				switch mode {
				case "unconfirmed":
					extra = `,"outcomeUnconfirmed":true`
				case "changing":
					extra = fmt.Sprintf(`,"structuredContent":%d`, i)
				}
				if stuckEnd(d, id, "read", false, extra) != nil {
					t.Fatal("ambiguous calls triggered nudge")
				}
			}
		})
	}
}

func TestStuckCommandErrorFingerprint(t *testing.T) {
	d := newStuckDetector()
	for i := 1; i <= 3; i++ {
		id := fmt.Sprint(i)
		stuckStart(d, id, "bash", `{"command":"not-found"}`)
		receipt := fmt.Sprintf(`{"job_id":"j%s","state":"failed","revision":%d,"exit_code":127,"output":"not found"}`, id, i)
		raw := []byte(fmt.Sprintf(`{"type":"tool_execution_end","toolCallId":%q,"toolName":"bash","result":{"isError":true,"content":[{"type":"text","text":%q}],"structuredContent":%s}}`, id, receipt, receipt))
		if n := d.toolEvent("tool_execution_end", raw, toolEventPayload(raw)); (n != nil) != (i == 3) {
			t.Fatalf("call %d: %v", i, n)
		}
	}
}
