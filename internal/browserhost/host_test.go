package browserhost

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"strings"
	"testing"
	"time"
)

const testScope = "0123456789abcdef0123456789abcdef"

func onlineHost() *Host { h := New(strings.Repeat("a", 64)); h.lastPoll = time.Now(); return h }
func waitPending(t *testing.T, h *Host, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		size := len(h.pending)
		h.mu.Unlock()
		if size == n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("pending queue did not reach expected size")
}
func TestTokenIsolationAndEnvironmentConsumption(t *testing.T) {
	token := strings.Repeat("a", 64)
	t.Setenv("BOTSTEAM_BROWSER_HOST_TOKEN", token)
	h := NewFromEnv()
	if !h.Authenticate(token) || h.Authenticate("") || h.Authenticate(strings.Repeat("b", 64)) || New("").Authenticate("") {
		t.Fatal("host authentication is not isolated")
	}
	if os.Getenv("BOTSTEAM_BROWSER_HOST_TOKEN") != "" {
		t.Fatal("Pi could inherit the host secret")
	}
	if h.Available() {
		t.Fatal("configured but never-polled host is not online")
	}
}

func TestStaleHostHeartbeatFailsFast(t *testing.T) {
	h := onlineHost()
	h.lastPoll = time.Now().Add(-HostLease - time.Millisecond)
	if h.Available() {
		t.Fatal("stale host remains online")
	}
	start := time.Now()
	if _, err := h.Execute(context.Background(), testScope, Input{Action: "reload"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("offline request waited for a command timeout")
	}
}
func TestPollResultIsOnceAndSerial(t *testing.T) {
	h := onlineHost()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		raw, err := h.Execute(ctx, testScope, Input{Action: "navigate", URL: "https://example.com"})
		if err == nil && string(raw) != `{"ok":true}` {
			err = errors.New("wrong result")
		}
		done <- err
	}()
	cmd, err := h.Poll(ctx)
	if err != nil || cmd == nil || cmd.Scope != testScope || cmd.Action != "navigate" || cmd.DeadlineMS <= time.Now().UnixMilli() {
		t.Fatalf("poll = %+v %v", cmd, err)
	}
	short, stop := context.WithTimeout(ctx, 10*time.Millisecond)
	defer stop()
	if duplicate, err := h.Poll(short); err != nil || duplicate != nil {
		t.Fatal("uncompleted command was redelivered")
	}
	if err = h.Complete(strings.Repeat("f", 32), json.RawMessage(`{}`), ""); !errors.Is(err, ErrUnknown) {
		t.Fatal("unknown result accepted")
	}
	if err = h.Complete(cmd.ID, json.RawMessage(`{"ok":true}`), ""); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if !errors.Is(h.Complete(cmd.ID, json.RawMessage(`{}`), ""), ErrUnknown) {
		t.Fatal("duplicate result accepted")
	}
	waitPending(t, h, 0)
}
func TestTimeoutCancellationCleanupNoRedelivery(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		t.Run(map[bool]string{true: "delivered", false: "queued"}[delivered], func(t *testing.T) {
			h := onlineHost()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := h.Execute(ctx, testScope, Input{Action: "reload"}); done <- err }()
			waitPending(t, h, 1)
			var cmd *Command
			if delivered {
				var err error
				cmd, err = h.Poll(ctx)
				if err != nil || cmd == nil {
					t.Fatal(err)
				}
			}
			if !errors.Is(<-done, context.DeadlineExceeded) {
				t.Fatal("request did not expire")
			}
			waitPending(t, h, 0)
			short, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer stop()
			if cmd, err := h.Poll(short); cmd != nil || err != nil {
				t.Fatal("expired command was retried")
			}
			if delivered && !errors.Is(h.Complete(cmd.ID, json.RawMessage(`{}`), ""), ErrUnknown) {
				t.Fatal("late result accepted")
			}
		})
	}
}
func TestBoundedQueueAndOffline(t *testing.T) {
	h := New(strings.Repeat("a", 64))
	if _, err := h.Execute(context.Background(), testScope, Input{Action: "reload"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	h = onlineHost()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, MaxPending)
	for i := 0; i < MaxPending; i++ {
		go func() { _, err := h.Execute(ctx, testScope, Input{Action: "reload"}); done <- err }()
	}
	waitPending(t, h, MaxPending)
	if _, err := h.Execute(ctx, testScope, Input{Action: "reload"}); !errors.Is(err, ErrBusy) {
		t.Fatal("unbounded queue", err)
	}
	cancel()
	for i := 0; i < MaxPending; i++ {
		<-done
	}
	waitPending(t, h, 0)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.queue) != 0 {
		t.Fatal("cancelled queue retained data")
	}
}
func TestValidationBoundsAndHostErrorsRedacted(t *testing.T) {
	for _, in := range []Input{{Action: "navigate", URL: "file:///etc/passwd"}, {Action: "navigate", URL: "https://u:secret@example.com"}, {Action: "navigate", URL: "javascript:alert(1)"}, {Action: "click", UID: "e1"}, {Action: "fill", UID: "e1", SnapshotID: "../../scope"}, {Action: "evaluate", Expression: strings.Repeat("x", 65537)}, {Action: "console", Limit: 101}, {Action: "cdp", Method: "Network.getCookies"}, {Action: "cdp", Method: "Page.bringToFront"}, {Action: "cdp", Method: "DOM.getDocument", Params: json.RawMessage(`[]`)}, {Action: "press"}, {Action: "press", Key: "Enter\n"}, {Action: "press", Key: strings.Repeat("a", 33)}, {Action: "press", Key: "Enter", UID: "e1"}, {Action: "click", UID: "e1", SnapshotID: "snapshot-1", Key: "Enter"}} {
		if in.Validate() == nil {
			t.Fatalf("accepted unsafe input: %s", in.Action)
		}
	}
	if (Input{Action: "click", UID: "e1", SnapshotID: "snapshot-1"}).Validate() != nil {
		t.Fatal("real UID pair rejected")
	}
	for _, in := range []Input{{Action: "press", Key: "Enter"}, {Action: "press", Key: "Control+k"}, {Action: "press", Key: "Tab", UID: "e2", SnapshotID: "snapshot-1"}} {
		if err := in.Validate(); err != nil || in.Capability() != "browser_control" {
			t.Fatalf("press %+v: %v", in, err)
		}
	}
	if validateResult(Input{Action: "evaluate"}, json.RawMessage(`{"value":"`+strings.Repeat("x", 65536)+`"}`)) == nil {
		t.Fatal("unbounded evaluate result")
	}
	h := onlineHost()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := h.Execute(ctx, testScope, Input{Action: "reload"}); done <- err }()
	cmd, _ := h.Poll(ctx)
	if err := h.Complete(cmd.ID, nil, "secret-token expression private HTML"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrHost) || strings.Contains(err.Error(), "secret") {
		t.Fatal("host error was reflected", err)
	}
}
func TestNormalizeDropsOnlyInapplicableOptions(t *testing.T) {
	// Real sessions sent snapshot with limit; that wasted the whole call.
	in := Input{Action: "snapshot", Limit: 45, FullPage: true}
	in.Normalize()
	if err := in.Validate(); err != nil || in.Limit != 0 || in.FullPage {
		t.Fatalf("harmless option still rejected: %v %+v", err, in)
	}
	keep := Input{Action: "console", Limit: 20}
	keep.Normalize()
	if keep.Limit != 20 {
		t.Fatal("console limit dropped")
	}
	for _, in := range []Input{{Action: "snapshot", URL: "https://example.com"}, {Action: "click", UID: "e1", SnapshotID: "s", Text: "x"}, {Action: "reload", Expression: "1"}} {
		in.Normalize()
		if in.Validate() == nil {
			t.Fatalf("behavior-changing field accepted: %+v", in)
		}
	}
}
func TestScreenshotValidation(t *testing.T) {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 4)), nil)
	result := map[string]any{"image_base64": base64.StdEncoding.EncodeToString(buf.Bytes()), "mime_type": "image/jpeg", "width": 8, "height": 4}
	raw, _ := json.Marshal(result)
	if err := validateResult(Input{Action: "screenshot"}, raw); err != nil {
		t.Fatal(err)
	}
	if validateResult(Input{Action: "evaluate"}, raw) == nil {
		t.Fatal("image accepted in evaluate response")
	}
	result["width"] = 999999
	raw, _ = json.Marshal(result)
	if validateResult(Input{Action: "screenshot"}, raw) == nil {
		t.Fatal("forged dimensions accepted")
	}
	if validateResult(Input{Action: "snapshot"}, json.RawMessage(`{"tree":"hello"}`)) == nil {
		t.Fatal("snapshot without version accepted")
	}
}

func TestObservationAndControlCapabilitiesStaySeparate(t *testing.T) {
	for _, action := range []string{"snapshot", "screenshot", "console"} {
		if (Input{Action: action}).Capability() != "browser_observe" {
			t.Fatal("observation grant mismatch", action)
		}
	}
	for _, action := range []string{"navigate", "click", "fill", "press", "evaluate", "cdp", "back", "forward", "reload"} {
		if (Input{Action: action}).Capability() != "browser_control" {
			t.Fatal("control grant mismatch", action)
		}
	}
}

func TestCancelledDeliveredCommandKeepsSerialGate(t *testing.T) {
	h := onlineHost()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	firstCtx, stop := context.WithCancel(ctx)
	firstDone := make(chan error, 1)
	go func() { _, err := h.Execute(firstCtx, testScope, Input{Action: "reload"}); firstDone <- err }()
	first, err := h.Poll(ctx)
	if err != nil || first == nil {
		t.Fatal("first delivery missing", err)
	}
	stop()
	if !errors.Is(<-firstDone, context.Canceled) {
		t.Fatal("caller was not cancelled")
	}
	secondDone := make(chan error, 1)
	go func() { _, err := h.Execute(ctx, testScope, Input{Action: "back"}); secondDone <- err }()
	waitPending(t, h, 1)
	short, stopPoll := context.WithTimeout(ctx, 5*time.Millisecond)
	defer stopPoll()
	if command, err := h.Poll(short); command != nil || err != nil {
		t.Fatal("second command overlapped cancelled in-flight side effect")
	}
	if !errors.Is(h.Complete(first.ID, json.RawMessage(`{}`), ""), ErrUnknown) {
		t.Fatal("cancelled command retained its result waiter")
	}
	second, err := h.Poll(ctx)
	if err != nil || second == nil || second.ID == first.ID || second.Action != "back" {
		t.Fatal("gate was not released after host completed cancelled action")
	}
	if err := h.Complete(second.ID, json.RawMessage(`{"ok":true}`), ""); err != nil {
		t.Fatal(err)
	}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
}

func TestStartupHeartbeatAndActiveCommandStayOnline(t *testing.T) {
	h := New(strings.Repeat("x", 64))
	h.Heartbeat()
	if !h.Available() {
		t.Fatal("authenticated startup did not establish readiness")
	}
	h.mu.Lock()
	h.lastPoll = time.Now().Add(-HostLease - time.Second)
	h.activeID, h.activeUntil = "active", time.Now().Add(time.Second)
	h.mu.Unlock()
	if !h.Available() {
		t.Fatal("host was incorrectly offline while executing a real command")
	}
	h.mu.Lock()
	h.activeUntil = time.Now().Add(-time.Second)
	h.mu.Unlock()
	if h.Available() {
		t.Fatal("expired active command kept host online")
	}
}

func TestEmptyFillTextSurvivesHostCommandSerialization(t *testing.T) {
	input := Input{Action: "fill", UID: "e1", SnapshotID: "real-snapshot", Text: ""}
	if err := input.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(Command{ID: testScope, Scope: testScope, Input: input})
	if err != nil || !bytes.Contains(raw, []byte(`"text":""`)) {
		t.Fatalf("empty fill was omitted: %s %v", raw, err)
	}
}
