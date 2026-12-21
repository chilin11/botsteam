package piruntime

import (
	"testing"
	"testing/synctest"
	"time"
)

type rpcWriter struct{ short bool }

func (w rpcWriter) Write(b []byte) (int, error) {
	if w.short {
		return len(b) - 1, nil
	}
	return len(b), nil
}
func (rpcWriter) Close() error { return nil }

func TestRPCWriteFirstPrompt(t *testing.T) {
	for _, short := range []bool{true, false} {
		var starts, sends int
		c := &Client{started: true, stdin: rpcWriter{short}, writeSem: make(chan struct{}, 1)}
		c.SetRunObserver(&RunObserver{WriteStart: func(time.Time) { starts++ }, WriteComplete: func(time.Time) { sends++ }})
		for _, kind := range []string{"get_state", "prompt", "prompt"} {
			err := c.send(t.Context(), commandEnvelope{Type: kind}, nil)
			if (err != nil) != short {
				t.Fatalf("short=%v err=%v", short, err)
			}
		}
		if starts != 1 || short && sends != 0 || !short && sends != 1 {
			t.Fatalf("start=%d sent=%d", starts, sends)
		}
	}
}

func TestPerformanceThinkingBeforeText(t *testing.T) {
	for _, raw := range []string{`{"assistantMessageEvent":{"type":"thinking_delta","delta":"private"}}`, `{"assistantMessageEvent":{"type":"text_delta","delta":""}}`, `{"first_stream_event_ms":33}`, `{"assistantMessageEvent":{"type":"text_delta","delta":"  "}}`} {
		if visibleTextDelta([]byte(raw)) {
			t.Fatal(raw)
		}
	}
	if !visibleTextDelta([]byte(`{"assistantMessageEvent":{"type":"text_delta","delta":"字"}}`)) {
		t.Fatal("missed visible text")
	}
}

func TestPerformanceReliableQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := make(chan EventRecord, 1)
		c := &Client{}
		var depth, blocked int
		c.SetRunObserver(&RunObserver{Queue: func(d int, full bool, wait time.Duration) {
			depth = max(depth, d)
			if full && wait > 0 {
				blocked++
			}
		}})
		c.enqueueReliable(ch, EventRecord{ID: "first"})
		first := make(chan string, 1)
		go func() { time.Sleep(20 * time.Millisecond); first <- (<-ch).ID }()
		c.enqueueReliable(ch, EventRecord{ID: "second"})
		if <-first != "first" || (<-ch).ID != "second" || depth != 1 || blocked != 1 {
			t.Fatalf("depth=%d blocked=%d", depth, blocked)
		}
	})
}
