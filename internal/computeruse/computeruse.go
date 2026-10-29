// Package computeruse lets a run observe and operate the macOS desktop.
// Every call is approved by the permission broker before it reaches this
// package; the desktop is one shared device, so calls are serialized.
package computeruse

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed helper.js
var helperJS string

// MaxImageEdge keeps screenshots legible while bounding model image tokens.
const MaxImageEdge = 1440

var (
	ErrUnsupported   = errors.New("Computer Use is only available on macOS")
	ErrNoScreenshot  = errors.New("take computer_screenshot first; coordinates use the latest screenshot's pixel space")
	ErrScreenCapture = errors.New("macOS Screen Recording permission is not granted to BotsTeam (System Settings → Privacy & Security → Screen Recording), then restart BotsTeam")
	ErrAccessibility = errors.New("macOS Accessibility permission is not granted to BotsTeam (System Settings → Privacy & Security → Accessibility), then retry")
)

// Runner executes a host command; tests replace it.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return out, fmt.Errorf("%s failed: %v %s", filepath.Base(name), err, msg)
	}
	return out, nil
}

type frame struct {
	imageW, imageH   int
	pointsW, pointsH float64
}

type Service struct {
	mu     sync.Mutex
	frames map[string]frame
	order  []string
	// prompted limits the system consent alert + Settings pane to once per app launch per permission.
	prompted map[string]bool
	run      Runner
	goos     string
	sleep    func(time.Duration)
}

func New() *Service { return newService(execRunner, runtime.GOOS) }

// NewWithRunner is for tests and alternate hosts; it never touches the real desktop by itself.
func NewWithRunner(run Runner, goos string) *Service {
	s := newService(run, goos)
	s.sleep = func(time.Duration) {}
	return s
}

func newService(run Runner, goos string) *Service {
	return &Service{frames: map[string]frame{}, prompted: map[string]bool{}, run: run, goos: goos, sleep: time.Sleep}
}

type screenInfo struct {
	Width           float64 `json:"width"`
	Height          float64 `json:"height"`
	Scale           float64 `json:"scale"`
	ScreenRecording bool    `json:"screen_recording"`
	Accessibility   bool    `json:"accessibility"`
}

func (s *Service) helper(ctx context.Context, payload map[string]any) ([]byte, error) {
	arg, _ := json.Marshal(payload)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.run(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", helperJS, string(arg))
}

func (s *Service) info(ctx context.Context) (screenInfo, error) {
	var info screenInfo
	out, err := s.helper(ctx, map[string]any{"op": "info"})
	if err != nil {
		return info, err
	}
	if err = json.Unmarshal(bytes.TrimSpace(out), &info); err != nil || info.Width <= 0 || info.Height <= 0 {
		return info, errors.New("could not read the main display geometry")
	}
	return info, nil
}

var settingsPanes = map[string]string{
	"screen":        "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	"accessibility": "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
}

// requestAccess asks macOS for a missing permission. Apps cannot grant
// themselves TCC access, so the first miss per launch shows the system consent
// alert and opens the matching Settings pane; later misses only report.
// Callers hold s.mu.
func (s *Service) requestAccess(ctx context.Context, kind string) error {
	base, hint := ErrScreenCapture, "after enabling it, BotsTeam must be restarted"
	if kind == "accessibility" {
		base, hint = ErrAccessibility, "it applies immediately after enabling"
	}
	if s.prompted[kind] {
		return fmt.Errorf("%w. The system prompt was already shown in this session; ask the user to enable BotsTeam in System Settings (%s)", base, hint)
	}
	s.prompted[kind] = true
	_, _ = s.helper(ctx, map[string]any{"op": "request", "kind": kind})
	octx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, _ = s.run(octx, "/usr/bin/open", settingsPanes[kind])
	return fmt.Errorf("%w. BotsTeam just showed the macOS permission prompt and opened the matching System Settings pane; ask the user to switch on BotsTeam there (%s), then retry. Do not retry in a loop", base, hint)
}

// Screenshot is the main display, downscaled to MaxImageEdge as JPEG.
type Screenshot struct {
	Data          []byte  `json:"-"`
	MimeType      string  `json:"mime_type"`
	Width         int     `json:"width"`
	Height        int     `json:"height"`
	ScreenWidth   float64 `json:"screen_points_width"`
	ScreenHeight  float64 `json:"screen_points_height"`
	Accessibility bool    `json:"accessibility_granted"`
}

func (s *Service) Screenshot(ctx context.Context, runID string) (*Screenshot, error) {
	if s.goos != "darwin" {
		return nil, ErrUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := s.info(ctx)
	if err != nil {
		return nil, err
	}
	if !info.ScreenRecording {
		return nil, s.requestAccess(ctx, "screen")
	}
	dir, err := os.MkdirTemp("", "botsteam-cu-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	raw, out := filepath.Join(dir, "screen.png"), filepath.Join(dir, "screen.jpg")
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err = s.run(cctx, "/usr/sbin/screencapture", "-x", "-m", "-t", "png", raw); err != nil {
		return nil, err
	}
	if _, err = s.run(cctx, "/usr/bin/sips", "-s", "format", "jpeg", "-s", "formatOptions", "70", "-Z", fmt.Sprint(MaxImageEdge), raw, "--out", out); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("screenshot could not be decoded")
	}
	s.remember(runID, frame{imageW: cfg.Width, imageH: cfg.Height, pointsW: info.Width, pointsH: info.Height})
	return &Screenshot{Data: data, MimeType: "image/jpeg", Width: cfg.Width, Height: cfg.Height, ScreenWidth: info.Width, ScreenHeight: info.Height, Accessibility: info.Accessibility}, nil
}

func (s *Service) remember(runID string, f frame) {
	if _, ok := s.frames[runID]; !ok {
		s.order = append(s.order, runID)
		if len(s.order) > 64 {
			delete(s.frames, s.order[0])
			s.order = s.order[1:]
		}
	}
	s.frames[runID] = f
}

// Action is one desktop operation in the latest screenshot's pixel space.
type Action struct {
	Action string   `json:"action"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	ToX    *float64 `json:"to_x,omitempty"`
	ToY    *float64 `json:"to_y,omitempty"`
	Text   string   `json:"text,omitempty"`
	Keys   string   `json:"keys,omitempty"`
	DX     int      `json:"dx,omitempty"`
	DY     int      `json:"dy,omitempty"`
	App    string   `json:"app,omitempty"`
	MS     int      `json:"ms,omitempty"`
}

var appName = regexp.MustCompile(`^[\p{L}\p{N} ._()&+'-]{1,64}$`)

// Describe validates the action and returns a user-facing approval summary.
func (a Action) Describe() (string, error) {
	pos := func() string {
		if a.X == nil || a.Y == nil {
			return "?"
		}
		return fmt.Sprintf("(%.0f, %.0f)", *a.X, *a.Y)
	}
	switch a.Action {
	case "click", "double_click", "right_click", "move":
		if a.X == nil || a.Y == nil {
			return "", fmt.Errorf("%s requires x and y", a.Action)
		}
		return fmt.Sprintf("%s at %s", a.Action, pos()), nil
	case "drag":
		if a.X == nil || a.Y == nil || a.ToX == nil || a.ToY == nil {
			return "", errors.New("drag requires x, y, to_x and to_y")
		}
		return fmt.Sprintf("drag %s → (%.0f, %.0f)", pos(), *a.ToX, *a.ToY), nil
	case "scroll":
		if a.X == nil || a.Y == nil || (a.DX == 0 && a.DY == 0) || abs(a.DX) > 50 || abs(a.DY) > 50 {
			return "", errors.New("scroll requires x, y and dx/dy within ±50 lines")
		}
		return fmt.Sprintf("scroll at %s by dx=%d dy=%d", pos(), a.DX, a.DY), nil
	case "type":
		if a.Text == "" || utf8.RuneCountInString(a.Text) > 2000 || strings.ContainsRune(a.Text, 0) {
			return "", errors.New("type requires 1-2000 characters of text")
		}
		preview := a.Text
		if utf8.RuneCountInString(preview) > 200 {
			preview = string([]rune(preview)[:200]) + "…"
		}
		return fmt.Sprintf("type %d characters into the focused app: %q", utf8.RuneCountInString(a.Text), preview), nil
	case "key":
		if _, _, err := parseKeys(a.Keys); err != nil {
			return "", err
		}
		return "press " + strings.ToLower(strings.TrimSpace(a.Keys)), nil
	case "open_app":
		if !appName.MatchString(a.App) {
			return "", errors.New("open_app requires an application name (no paths)")
		}
		return "open application " + a.App, nil
	case "wait":
		if a.MS < 50 || a.MS > 5000 {
			return "", errors.New("wait requires ms between 50 and 5000")
		}
		return fmt.Sprintf("wait %d ms", a.MS), nil
	}
	return "", fmt.Errorf("unknown action %q", a.Action)
}

// Observation-free actions never need a prior screenshot or Accessibility.
func (a Action) needsPointer() bool {
	switch a.Action {
	case "click", "double_click", "right_click", "move", "drag", "scroll":
		return true
	}
	return false
}

func (s *Service) Act(ctx context.Context, runID string, a Action) (map[string]any, error) {
	if s.goos != "darwin" {
		return nil, ErrUnsupported
	}
	if _, err := a.Describe(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Action == "wait" {
		s.sleep(time.Duration(a.MS) * time.Millisecond)
		return map[string]any{"ok": true}, nil
	}
	if a.Action == "open_app" {
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if _, err := s.run(cctx, "/usr/bin/open", "-a", a.App); err != nil {
			return nil, err
		}
		s.sleep(800 * time.Millisecond)
		return done(nil), nil
	}
	info, err := s.info(ctx)
	if err != nil {
		return nil, err
	}
	if !info.Accessibility {
		return nil, s.requestAccess(ctx, "accessibility")
	}
	payload := map[string]any{}
	if a.needsPointer() {
		f, ok := s.frames[runID]
		if !ok {
			return nil, ErrNoScreenshot
		}
		x, y, err := f.toPoints(*a.X, *a.Y)
		if err != nil {
			return nil, err
		}
		payload["x"], payload["y"] = x, y
		if a.Action == "drag" {
			x2, y2, err := f.toPoints(*a.ToX, *a.ToY)
			if err != nil {
				return nil, err
			}
			payload["x2"], payload["y2"] = x2, y2
		}
	}
	switch a.Action {
	case "click":
		payload["op"], payload["button"], payload["count"] = "click", "left", 1
	case "double_click":
		payload["op"], payload["button"], payload["count"] = "click", "left", 2
	case "right_click":
		payload["op"], payload["button"], payload["count"] = "click", "right", 1
	case "move":
		payload["op"] = "move"
	case "drag":
		payload["op"] = "drag"
	case "scroll":
		payload["op"], payload["dx"], payload["dy"] = "scroll", a.DX, a.DY
	case "key":
		code, flags, _ := parseKeys(a.Keys)
		payload["op"], payload["code"], payload["flags"] = "key", code, flags
	case "type":
		payload["op"], payload["text"] = "paste", a.Text
	}
	out, err := s.helper(ctx, payload)
	if err != nil {
		return nil, err
	}
	s.sleep(300 * time.Millisecond)
	var extra map[string]any
	_ = json.Unmarshal(bytes.TrimSpace(out), &extra)
	return done(extra), nil
}

func done(extra map[string]any) map[string]any {
	result := map[string]any{"ok": true, "note": "Input was delivered; take a new computer_screenshot to verify the effect. Delivery is not proof of success."}
	if restored, ok := extra["clipboard_restored"].(bool); ok {
		result["clipboard_restored"] = restored
	}
	return result
}

func (f frame) toPoints(x, y float64) (float64, float64, error) {
	if x < 0 || y < 0 || x >= float64(f.imageW) || y >= float64(f.imageH) {
		return 0, 0, fmt.Errorf("coordinate (%.0f, %.0f) is outside the %dx%d screenshot", x, y, f.imageW, f.imageH)
	}
	return x * f.pointsW / float64(f.imageW), y * f.pointsH / float64(f.imageH), nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

var modifierFlags = map[string]int{
	"cmd": 1 << 20, "command": 1 << 20, "shift": 1 << 17, "ctrl": 1 << 18, "control": 1 << 18,
	"alt": 1 << 19, "option": 1 << 19, "opt": 1 << 19, "fn": 1 << 23,
}

// ANSI US virtual key codes.
var keyCodes = map[string]int{
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11, "q": 12,
	"w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23,
	"=": 24, "9": 25, "7": 26, "-": 27, "8": 28, "0": 29, "]": 30, "o": 31, "u": 32, "[": 33, "i": 34,
	"p": 35, "l": 37, "j": 38, "'": 39, "k": 40, ";": 41, "\\": 42, ",": 43, "/": 44, "n": 45, "m": 46,
	".": 47, "`": 50, "return": 36, "enter": 36, "tab": 48, "space": 49, "delete": 51, "backspace": 51,
	"escape": 53, "esc": 53, "forward_delete": 117, "home": 115, "end": 119, "page_up": 116,
	"page_down": 121, "left": 123, "right": 124, "down": 125, "up": 126,
	"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97, "f7": 98, "f8": 100, "f9": 101,
	"f10": 109, "f11": 103, "f12": 111,
}

// parseKeys accepts "cmd+shift+s", "return", "esc".
func parseKeys(spec string) (int, int, error) {
	parts := strings.Split(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(spec), " ", "")), "+")
	if spec == "" || len(parts) > 5 {
		return 0, 0, errors.New("key requires a combination like cmd+s, return or esc")
	}
	flags, code := 0, -1
	for i, part := range parts {
		if flag, ok := modifierFlags[part]; ok && i < len(parts)-1 {
			flags |= flag
			continue
		}
		c, ok := keyCodes[part]
		if !ok || i != len(parts)-1 {
			return 0, 0, fmt.Errorf("unsupported key %q", part)
		}
		code = c
	}
	if code < 0 {
		return 0, 0, errors.New("key combination needs a non-modifier key")
	}
	return code, flags, nil
}
