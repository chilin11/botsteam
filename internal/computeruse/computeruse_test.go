package computeruse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeHost struct {
	info    screenInfo
	calls   [][]string
	helpers []map[string]any
}

func (f *fakeHost) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string{name}, args...))
	switch name {
	case "/usr/bin/osascript":
		var payload map[string]any
		_ = json.Unmarshal([]byte(args[len(args)-1]), &payload)
		f.helpers = append(f.helpers, payload)
		if payload["op"] == "info" {
			return json.Marshal(f.info)
		}
		return []byte(`{"ok":true}`), nil
	case "/usr/sbin/screencapture":
		return nil, nil
	case "/usr/bin/sips":
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1440, 810)), nil)
		return nil, os.WriteFile(args[len(args)-1], buf.Bytes(), 0o600)
	}
	return nil, nil
}

func newFake(info screenInfo) (*Service, *fakeHost) {
	host := &fakeHost{info: info}
	s := newService(host.run, "darwin")
	s.sleep = func(time.Duration) {}
	return s, host
}

func f(v float64) *float64 { return &v }

func TestScreenshotScalesCoordinatesIntoScreenPoints(t *testing.T) {
	s, host := newFake(screenInfo{Width: 2560, Height: 1440, Scale: 2, ScreenRecording: true, Accessibility: true})
	if _, err := s.Act(context.Background(), "run1", Action{Action: "click", X: f(10), Y: f(10)}); !errors.Is(err, ErrNoScreenshot) {
		t.Fatalf("pointer action before screenshot = %v, want ErrNoScreenshot", err)
	}
	shot, err := s.Screenshot(context.Background(), "run1")
	if err != nil || shot.Width != 1440 || shot.Height != 810 || shot.MimeType != "image/jpeg" || len(shot.Data) == 0 {
		t.Fatalf("screenshot = %+v, %v", shot, err)
	}
	if _, err = s.Act(context.Background(), "run1", Action{Action: "double_click", X: f(720), Y: f(405)}); err != nil {
		t.Fatal(err)
	}
	last := host.helpers[len(host.helpers)-1]
	if last["op"] != "click" || last["x"].(float64) != 1280 || last["y"].(float64) != 720 || last["count"].(float64) != 2 {
		t.Fatalf("helper payload = %v, want point (1280,720) double click", last)
	}
	if _, err = s.Act(context.Background(), "run1", Action{Action: "click", X: f(1440), Y: f(1)}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("out-of-bounds click = %v", err)
	}
	if _, err = s.Act(context.Background(), "other-run", Action{Action: "move", X: f(1), Y: f(1)}); !errors.Is(err, ErrNoScreenshot) {
		t.Fatalf("another run must not reuse this run's geometry: %v", err)
	}
}

func TestPermissionsAndPlatformAreReportedHonestly(t *testing.T) {
	s, host := newFake(screenInfo{Width: 100, Height: 100, ScreenRecording: false, Accessibility: false})
	count := func(op, kind, pane string) (prompts, panes int) {
		for _, h := range host.helpers {
			if h["op"] == op && h["kind"] == kind {
				prompts++
			}
		}
		for _, c := range host.calls {
			if c[0] == "/usr/bin/open" && len(c) == 2 && strings.Contains(c[1], pane) {
				panes++
			}
		}
		return
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Screenshot(context.Background(), "r"); !errors.Is(err, ErrScreenCapture) || !strings.Contains(err.Error(), "restart") {
			t.Fatalf("missing screen recording = %v", err)
		}
		if _, err := s.Act(context.Background(), "r", Action{Action: "key", Keys: "cmd+s"}); !errors.Is(err, ErrAccessibility) {
			t.Fatalf("missing accessibility = %v", err)
		}
	}
	if p, o := count("request", "screen", "Privacy_ScreenCapture"); p != 1 || o != 1 {
		t.Fatalf("screen recording prompt/pane = %d/%d, want once per launch", p, o)
	}
	if p, o := count("request", "accessibility", "Privacy_Accessibility"); p != 1 || o != 1 {
		t.Fatalf("accessibility prompt/pane = %d/%d, want once per launch", p, o)
	}
	for _, h := range host.helpers {
		if h["op"] == "key" {
			t.Fatal("input must not be sent without accessibility")
		}
	}
	linux := newService(func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("must not run host commands")
		return nil, nil
	}, "linux")
	if _, err := linux.Screenshot(context.Background(), "r"); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestKeyTypeAndOpenAppPayloads(t *testing.T) {
	s, host := newFake(screenInfo{Width: 1000, Height: 500, ScreenRecording: true, Accessibility: true})
	if _, err := s.Act(context.Background(), "r", Action{Action: "key", Keys: "Cmd + Shift + S"}); err != nil {
		t.Fatal(err)
	}
	last := host.helpers[len(host.helpers)-1]
	if last["code"].(float64) != 1 || int(last["flags"].(float64)) != 1<<20|1<<17 {
		t.Fatalf("key payload = %v", last)
	}
	if _, err := s.Act(context.Background(), "r", Action{Action: "type", Text: "你好 world"}); err != nil {
		t.Fatal(err)
	}
	if last = host.helpers[len(host.helpers)-1]; last["op"] != "paste" || last["text"] != "你好 world" {
		t.Fatalf("type payload = %v", last)
	}
	if _, err := s.Act(context.Background(), "r", Action{Action: "open_app", App: "Safari"}); err != nil {
		t.Fatal(err)
	}
	if call := host.calls[len(host.calls)-1]; strings.Join(call, " ") != "/usr/bin/open -a Safari" {
		t.Fatalf("open call = %v", call)
	}
}

func TestActionValidation(t *testing.T) {
	bad := []Action{
		{Action: "click"}, {Action: "drag", X: f(1), Y: f(1)}, {Action: "scroll", X: f(1), Y: f(1)},
		{Action: "scroll", X: f(1), Y: f(1), DY: 99}, {Action: "type"}, {Action: "key", Keys: "cmd"},
		{Action: "key", Keys: "cmd+ä"}, {Action: "open_app", App: "/Applications/Evil.app"},
		{Action: "open_app", App: "a;rm -rf"}, {Action: "wait", MS: 10}, {Action: "shell"},
	}
	for _, a := range bad {
		if _, err := a.Describe(); err == nil {
			t.Errorf("%+v should be rejected", a)
		}
	}
	desc, err := Action{Action: "type", Text: strings.Repeat("密", 300)}.Describe()
	if err != nil || !strings.Contains(desc, "300 characters") || !strings.Contains(desc, "…") {
		t.Fatalf("type summary = %q, %v", desc, err)
	}
}
