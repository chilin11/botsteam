package engine

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCommandOutputHubRingBufferNewlineAlignmentAndSubscribe(t *testing.T) {
	hub := newCommandOutputHub()
	hub.maxBuf = 48

	hub.Publish("task_1", "call_1", "\x1b[32mline-one-alpha\x1b[0m\n")
	hub.Publish("task_1", "call_1", "line-two-beta\n")
	hub.Publish("task_1", "call_1", "line-three-gamma\n")

	snap, ch, unsub := hub.Subscribe("task_1", "call_1")
	defer unsub()
	if !snap.Truncated {
		t.Fatalf("expected buffer to truncate beyond 48 bytes: %+v", snap)
	}
	if strings.Contains(snap.Output, "alpha") {
		t.Fatalf("expected oldest line to be evicted cleanly on newline boundary: %q", snap.Output)
	}
	if !strings.HasPrefix(snap.Output, "line-two-beta\n") && !strings.HasPrefix(snap.Output, "line-three-gamma\n") {
		t.Fatalf("expected newline-aligned trim without torn ANSI prefix, got %q", snap.Output)
	}

	hub.Publish("task_1", "call_1", "live-delta\n")
	if got := <-ch; got.Delta != "live-delta\n" || got.Reset {
		t.Fatalf("subscriber got %+v, want live-delta", got)
	}
	hub.Finish("task_1", "call_1")
	if _, open := <-ch; open {
		t.Fatal("expected subscriber channel to close on Finish")
	}
	finalSnap, ok := hub.Snapshot("task_1", "call_1")
	if !ok || !finalSnap.Done || !strings.HasSuffix(finalSnap.Output, "live-delta\n") {
		t.Fatalf("unexpected final snapshot: %+v ok=%v", finalSnap, ok)
	}
}

// Pi's bash sends its whole current output on every tool_execution_update;
// the hub must not append each cumulative snapshot again.
func TestCommandOutputHubCumulativePartialResults(t *testing.T) {
	e := &Engine{commandHub: newCommandOutputHub()}
	update := func(text string) {
		raw, _ := json.Marshal(map[string]any{
			"type": "tool_execution_update", "toolCallId": "call_1",
			"partialResult": map[string]any{"content": []map[string]any{{"type": "text", "text": text}}},
		})
		e.publishToolOutputDelta("task_1", raw)
	}
	update("") // Pi's initial empty update
	_, ch, unsub := e.commandHub.Subscribe("task_1", "call_1")
	defer unsub()
	update("a\n")
	update("a\nb\n")
	update("a\nb\n") // unchanged snapshot: nothing to send
	if snap, _ := e.commandHub.Snapshot("task_1", "call_1"); snap.Output != "a\nb\n" {
		t.Fatalf("cumulative snapshots duplicated output: %q", snap.Output)
	}
	if got := <-ch; got.Delta != "a\n" {
		t.Fatalf("first update = %+v", got)
	}
	if got := <-ch; got.Delta != "b\n" {
		t.Fatalf("second update should carry only the new suffix: %+v", got)
	}
	update("b\nc\n") // tool trimmed its head: replace, not append
	if got := <-ch; !got.Reset || got.Output != "b\nc\n" {
		t.Fatalf("head-trimmed snapshot should reset: %+v", got)
	}
	if snap, _ := e.commandHub.Snapshot("task_1", "call_1"); snap.Output != "b\nc\n" {
		t.Fatalf("buffer after reset = %q", snap.Output)
	}
	select {
	case extra := <-ch:
		t.Fatalf("unexpected extra update %+v", extra)
	default:
	}
}
