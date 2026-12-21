package computeruse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

type fakeHost struct {
	status    Status
	geo       geometry
	requests  []map[string]any
	err       error
	badReply  bool
	reply     string // canned helper reply for input operations
	delivered int
}

func (h *fakeHost) run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name != helperName || len(args) != 1 {
		return nil, fmt.Errorf("unexpected transport %s", name)
	}
	var a map[string]any
	if err := json.Unmarshal([]byte(args[0]), &a); err != nil {
		return nil, err
	}
	h.requests = append(h.requests, a)
	if h.err != nil {
		return nil, h.err
	}
	if h.badReply {
		return []byte(`{"ok":true}`), nil
	}
	switch a["op"] {
	case "status", "request":
		return json.Marshal(map[string]any{"ok": true, "supported": true, "screen_recording": h.status.ScreenRecording, "accessibility": h.status.Accessibility})
	case "capture":
		if !h.status.ScreenRecording {
			return []byte(`{"error":"screen"}`), nil
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1440, 810)), nil); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"ok": true, "geometry": h.geo, "jpeg": buf.Bytes(), "accessibility": h.status.Accessibility})
	case "open_app":
	default:
		if h.reply != "" {
			return []byte(h.reply), nil
		}
		if !h.status.Accessibility {
			return []byte(`{"error":"accessibility"}`), nil
		}
		got, ok := a["geometry"].(map[string]any)
		if !ok || got["foreground_pid"] != float64(h.geo.ForegroundPID) {
			return []byte(`{"error":"focus"}`), nil
		}
		if got["display_id"] != float64(h.geo.DisplayID) {
			return []byte(`{"error":"geometry"}`), nil
		}
		h.delivered++
	}
	return []byte(`{"ok":true}`), nil
}

func fake() (*Service, *fakeHost) {
	h := &fakeHost{status: Status{true, true, true}, geo: geometry{42, 2560, 1440, 5120, 2880, 0, 123}}
	return NewWithRunner(h.run, "darwin"), h
}
func f(v float64) *float64 { return &v }

func TestScreenshotAndStalePointer(t *testing.T) {
	s, h := fake()
	ctx := context.Background()
	click := Action{Action: "double_click", X: f(720), Y: f(405)}
	if _, err := s.Act(ctx, "r", click); !errors.Is(err, ErrNoScreenshot) {
		t.Fatal(err)
	}
	shot, err := s.Screenshot(ctx, "r")
	if err != nil || shot.Width != 1440 || shot.Height != 810 || shot.ScreenWidth != 2560 || shot.MimeType != "image/jpeg" {
		t.Fatal("invalid screenshot", err)
	}
	if _, err = s.Act(ctx, "r", click); err != nil {
		t.Fatal(err)
	}
	if len(h.requests) != 2 {
		t.Fatalf("expected one process per operation, got %d", len(h.requests))
	}
	a := h.requests[1]
	if a["op"] != "click" || a["button"] != "left" || a["count"] != float64(2) || a["x"] != float64(1280) || a["y"] != float64(720) {
		t.Fatal(a)
	}
	if _, err = s.Act(ctx, "other-run", click); !errors.Is(err, ErrNoScreenshot) {
		t.Fatal(err)
	}
	for _, x := range []float64{1440, -1, math.NaN()} {
		if _, err = s.Act(ctx, "r", Action{Action: "move", X: f(x), Y: f(0)}); err == nil {
			t.Fatalf("accepted point %v", x)
		}
	}
	h.geo.DisplayID++ // Same resolution/scale, but a different main display.
	if _, err = s.Act(ctx, "r", click); !errors.Is(err, errGeometry) {
		t.Fatal(err)
	}
	if _, err = s.Act(ctx, "r", click); !errors.Is(err, ErrNoScreenshot) {
		t.Fatal(err)
	}
	if len(h.requests) != 3 {
		t.Fatalf("input replayed: %d requests", len(h.requests))
	}
}

func TestExplicitPermissionRequestsAndReadOnlyStatus(t *testing.T) {
	s, h := fake()
	ctx := context.Background()
	h.status = Status{Supported: true}
	for i := 0; i < 2; i++ {
		if _, err := s.Screenshot(ctx, "r"); !errors.Is(err, ErrScreenCapture) {
			t.Fatal(err)
		}
		if _, err := s.Act(ctx, "r", Action{Action: "key", Keys: "cmd+s"}); !errors.Is(err, ErrNoScreenshot) {
			t.Fatal(err)
		}
		if st, err := s.Status(ctx); err != nil || st != h.status {
			t.Fatal(st, err)
		}
	}
	if _, err := s.RequestPermission(ctx, "both"); err == nil {
		t.Fatal("accepted invalid permission")
	}
	for _, k := range []string{"screen", "screen", "accessibility", "accessibility"} {
		if st, err := s.RequestPermissionOnce(ctx, k); err != nil || st != h.status {
			t.Fatal(st, err)
		}
	}
	if _, err := s.RequestPermission(ctx, "screen"); err != nil {
		t.Fatal(err)
	}
	if last := h.requests[len(h.requests)-1]; last["op"] != "request" || last["kind"] != "screen" || last["prompt"] != false {
		t.Fatal("manual retry must reopen the selected pane without repeating TCC prompt", last)
	}
	var prompts []any
	for _, a := range h.requests {
		if a["op"] == "request" {
			prompts = append(prompts, a["kind"])
		}
	}
	if !reflect.DeepEqual(prompts, []any{"screen", "accessibility", "screen"}) || len(h.requests) != 9 {
		t.Fatalf("unexpected requests: %v", h.requests)
	}
	h.status.Accessibility = true
	if st, err := s.Status(ctx); err != nil || st != h.status {
		t.Fatal("grant must be probed live", st, err)
	}
	h.badReply = true
	if _, err := s.Status(ctx); err == nil {
		t.Fatal("malformed response treated as permission state")
	}
	linux := NewWithRunner(func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("unexpected host operation")
		return nil, nil
	}, "linux")
	if st, err := linux.Status(ctx); err != nil || st != (Status{}) {
		t.Fatal(st, err)
	}
	if _, err := linux.RequestPermission(ctx, "screen"); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := linux.Screenshot(ctx, "r"); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestOneInputNoReplayAfterFailure(t *testing.T) {
	s, h := fake()
	ctx := context.Background()
	if _, err := s.Act(ctx, "r", Action{Action: "open_app", App: "TextEdit"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Screenshot(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	for _, a := range []Action{{Action: "key", Keys: "Cmd + Shift + S"}, {Action: "type", Text: "你好🙂"}} {
		if _, err := s.Act(ctx, "r", a); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.requests) != 4 || h.requests[2]["code"] != float64(1) || h.requests[2]["flags"] != float64(1<<20|1<<17) || h.requests[3]["text"] != "你好🙂" || h.requests[0]["app"] != "TextEdit" {
		t.Fatal(h.requests)
	}
	h.err = errors.New("response lost after posting")
	if _, err := s.Act(ctx, "r", Action{Action: "key", Keys: "a"}); !errors.Is(err, h.err) || len(h.requests) != 5 {
		t.Fatal(err, h.requests)
	}
}

func TestInputBoundToObservedForeground(t *testing.T) {
	ctx := context.Background()
	for _, a := range []Action{{Action: "key", Keys: "return"}, {Action: "type", Text: "private"}, {Action: "click", X: f(20), Y: f(20)}} {
		t.Run(a.Action, func(t *testing.T) {
			s, h := fake()
			if _, err := s.Screenshot(ctx, "other"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Act(ctx, "r", a); !errors.Is(err, ErrNoScreenshot) || len(h.requests) != 1 {
				t.Fatal("missing run frame", err)
			}
			if _, err := s.Screenshot(ctx, "r"); err != nil {
				t.Fatal(err)
			}
			h.geo.ForegroundPID++
			if _, err := s.Act(ctx, "r", a); !errors.Is(err, errFocus) {
				t.Fatal(err)
			}
			if _, err := s.Act(ctx, "r", a); !errors.Is(err, ErrNoScreenshot) {
				t.Fatal(err)
			}
			if h.delivered != 0 || len(h.requests) != 3 {
				t.Fatal("stale input posted or replayed", h.requests)
			}
		})
	}
}

func TestActionValidation(t *testing.T) {
	bad := []Action{{Action: "click"}, {Action: "drag", X: f(1), Y: f(1)}, {Action: "scroll", X: f(1), Y: f(1)},
		{Action: "scroll", X: f(1), Y: f(1), DY: 99}, {Action: "scroll", X: f(1), Y: f(1), DX: math.MinInt}, {Action: "type"},
		{Action: "key", Keys: "cmd"}, {Action: "key", Keys: "cmd+ä"}, {Action: "open_app", App: "/Applications/Evil.app"},
		{Action: "open_app", App: "a;rm -rf"}, {Action: "wait", MS: 10}, {Action: "shell"}}
	for _, a := range bad {
		if _, err := a.Describe(); err == nil {
			t.Errorf("accepted invalid action %+v", a)
		}
	}
	desc, err := Action{Action: "type", Text: strings.Repeat("密", 300)}.Describe()
	if err != nil || !strings.Contains(desc, "300 characters") || !strings.Contains(desc, "…") {
		t.Fatal(desc, err)
	}
}

// Run only from a directory containing the compiled native helper (see README).
// This exercises real executable resolution, transport and strict boolean decoding.
func TestNativeStatus(t *testing.T) {
	if runtime.GOOS != "darwin" || os.Getenv("BOTSTEAM_TEST_NATIVE_STATUS") != "1" {
		t.Skip("requires the sibling native helper and explicit read-only probe opt-in")
	}
	st, err := New().Status(context.Background())
	if err != nil || !st.Supported {
		t.Fatal(st, err)
	}
}
