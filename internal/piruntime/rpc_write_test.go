package piruntime

import (
	"encoding/json"
	"slices"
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

type startupWriter struct {
	client      *Client
	commands    []string
	state       State
	ignoreModel bool
}

func (w *startupWriter) Close() error { return nil }

func (w *startupWriter) Write(b []byte) (int, error) {
	var cmd struct{ ID, Type, Provider, ModelID, Level string }
	if err := json.Unmarshal(b, &cmd); err != nil {
		return 0, err
	}
	w.commands = append(w.commands, cmd.Type)
	data := json.RawMessage(`{}`)
	switch cmd.Type {
	case "get_state":
		data, _ = json.Marshal(w.state)
	case "get_available_thinking_levels":
		data = json.RawMessage(`{"levels":["high"]}`)
	case "set_model":
		if !w.ignoreModel {
			w.state.Model = ModelInfo{ID: cmd.ModelID, Provider: cmd.Provider, ContextWindow: 64000}
			w.state.SessionID = "corrected"
		}
	case "set_thinking_level":
		w.state.ThinkingLevel = cmd.Level
	case "set_auto_compaction":
		w.state.AutoCompactionEnabled = true
	}
	w.client.mu.Lock()
	w.client.pending[cmd.ID] <- &EventRecord{Success: true, Data: data}
	w.client.mu.Unlock()
	return len(b), nil
}

func TestStartupCorrectionReusesConfirmedState(t *testing.T) {
	for _, mode := range []string{"correct", "compaction", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			cfg := Config{ProviderID: "fixture", ModelID: "target", ThinkingLevel: "high", CommandTimeout: time.Second}
			want := []string{"get_state", "set_model", "get_available_thinking_levels", "set_thinking_level", "get_state"}
			if mode == "compaction" {
				cfg.AutoCompaction = new(true)
				want = append(want, "set_auto_compaction", "get_state")
			}
			c := &Client{cfg: cfg, started: true, pending: make(map[string]chan *EventRecord), writeSem: make(chan struct{}, 1)}
			w := &startupWriter{client: c, ignoreModel: mode == "mismatch"}
			c.stdin = w
			got, err := c.ConfirmStartup(t.Context())
			if !slices.Equal(w.commands, want) {
				t.Fatalf("RPCs = %v, want %v", w.commands, want)
			}
			if mode == "mismatch" {
				if err == nil || got != nil {
					t.Fatal("accepted incorrect model")
				}
			} else if err != nil || got.SessionID != "corrected" || got.ContextWindow != 64000 || got.ThinkingLevel != "high" {
				t.Fatalf("readback = %+v, %v", got, err)
			}
		})
	}
}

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
