package acp

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestBridgeNoProgress(t *testing.T) {
	for _, prompt := range []string{"ACP_TEST_STALL", "ACP_TEST_STALL_AFTER_TOOL", "ACP_TEST_STEER_WAIT"} {
		t.Run(prompt, func(t *testing.T) {
			m, cfg, _, log := fakeManager(t, true)
			cfg.TransportFactory = m.Factory(nil)
			m.progressTimeout = 200 * time.Millisecond
			t.Setenv("ACPTEST_STEER", "1")
			t.Setenv("ACPTEST_PROMPT_TRACE", log+".trace")
			_, err, events := runTurn(t, cfg, prompt)
			var failure *piruntime.Failure
			if !errors.As(err, &failure) || failure.Code != "acp_no_progress" || err.Error() != piruntime.ACPNoProgress {
				t.Fatalf("expected stalled turn, got %v", err)
			}
			trace, err := os.ReadFile(log + ".trace")
			if err != nil || strings.Count(string(trace), "\n") != 1 || m.Status().Running {
				t.Fatalf("unexpected replay, missing prompt or leaked agent: %v", err)
			}
			var toolDone bool
			for _, e := range events {
				if e.Type == "tool_execution_end" {
					toolDone = true
				}
			}
			if toolDone != (prompt == "ACP_TEST_STALL_AFTER_TOOL") {
				t.Fatalf("unexpected tool completion: %v", toolDone)
			}
		})
	}
}

func TestSteerDeliveryDoesNotPostponeStall(t *testing.T) {
	last := time.Now().Add(-76 * time.Second)
	b := &bridge{lastProgress: last, tools: map[string]*toolState{"read": {ended: true}}}
	b.outR, b.outW = io.Pipe()
	defer b.outR.Close()
	defer b.outW.Close()
	receipts := make(chan string, 1)
	go func() {
		raw, _ := io.ReadAll(b.outR)
		receipts <- string(raw)
	}()
	for i, text := range []string{"first correction", "second correction"} {
		sp := &steerPrompt{wire: text}
		b.steers = append(b.steers, sp)
		b.promptReplied(i, wireMessage{Result: []byte(`{"stopReason":"end_turn"}`)})
		if !sp.taken {
			t.Fatal("native steer not recorded")
		}
		if b.lastProgress != last || b.progressWaitLocked(75*time.Second) > 0 {
			t.Fatal("delivery reset the model clock after a completed tool")
		}
	}
	b.outW.Close()
	if raw := <-receipts; strings.Count(raw, `"role":"user"`) != 2 || !strings.Contains(raw, "first correction") || !strings.Contains(raw, "second correction") {
		t.Fatalf("missing steer deliveries: %q", raw)
	}
}

func TestProgressExcludesQuestionsAndLiveTools(t *testing.T) {
	b := &bridge{lastProgress: time.Now().Add(-time.Hour), asking: true}
	if b.progressWaitLocked(time.Minute) != time.Minute {
		t.Fatal("question counted against model time")
	}
	b.asking = false
	b.tools = map[string]*toolState{"done": {ended: true}, "long": {}}
	if b.progressWaitLocked(time.Minute) != time.Minute {
		t.Fatal("long tool counted against model time")
	}
	b.tools["long"].reported = &toolReport{}
	if b.progressWaitLocked(time.Minute) > 0 {
		t.Fatal("terminal tool awaiting exit evidence masked the stall")
	}
	b.lastProgress = time.Now()
	if b.progressWaitLocked(time.Minute) <= 0 {
		t.Fatal("recent progress ignored")
	}
}

func TestUnclosedToolDoesNotMaskLaterStall(t *testing.T) {
	b := &bridge{
		sessionID: "sess-1",
		active:    true,
		tools:     map[string]*toolState{"orphan": {name: "edit"}},
		cfg:       piruntime.Config{ACPRemoteSocket: "/tmp/unused.sock"},
	}
	b.outR, b.outW = io.Pipe()
	defer b.outR.Close()
	defer b.outW.Close()
	go io.Copy(io.Discard, b.outR)

	// Model text after an unclosed tool releases that tool from the stall clock.
	b.openMessage()
	b.lastProgress = time.Now().Add(-2 * time.Minute)
	if b.progressWaitLocked(time.Minute) > 0 {
		t.Fatal("unclosed tool masked stall after model resumed")
	}

	// An SSH-denied permission must not leave its tool blocking stall detection.
	b.tools["denied"] = &toolState{name: "bash"}
	if b.progressWaitLocked(time.Minute) != time.Minute {
		t.Fatal("active tool should pause stall clock before denial")
	}
	b.permission([]byte(`{"sessionId":"sess-1","toolCall":{"toolCallId":"denied","title":"Run shell"}}`))
	if b.progressWaitLocked(time.Minute) > 0 {
		t.Fatal("SSH-denied tool masked stall detection")
	}
}

func TestDefaultProgressTimeoutAllowsLargeToolCallGeneration(t *testing.T) {
	m := NewManager(t.TempDir())
	if m.progressTimeout != defaultProgressTimeout || m.progressTimeout < 3*time.Minute {
		t.Fatalf("unexpected default progressTimeout: %v", m.progressTimeout)
	}
	b := &bridge{lastProgress: time.Now().Add(-90 * time.Second)}
	if wait := b.progressWaitLocked(m.progressTimeout); wait <= 0 {
		t.Fatalf("90s silent tool-call generation should not trigger stall under default timeout %v (wait=%v)", m.progressTimeout, wait)
	}
	b.lastProgress = time.Now().Add(-m.progressTimeout - time.Second)
	if wait := b.progressWaitLocked(m.progressTimeout); wait > 0 {
		t.Fatalf("turn idle past default timeout %v must still trigger stall (wait=%v)", m.progressTimeout, wait)
	}
}
