// Package computeruse lets a run observe and operate the macOS desktop.
// Run operations require prior broker approval. The desktop is one shared device,
// so the service serializes screenshots and input.
package computeruse

import (
	"bytes"
	"context"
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

const helperName = "BotsTeam-computer-use"

// MaxImageEdge keeps screenshots legible while bounding model image tokens.
const MaxImageEdge = 1440

var (
	ErrUnsupported   = errors.New("Computer Use is only available on macOS")
	ErrNoScreenshot  = errors.New("use open_app for the intended app, then take computer_screenshot in this run before sending input")
	ErrScreenCapture = errors.New("macOS Screen Recording permission is not granted to BotsTeam (System Settings → Privacy & Security → Screen Recording), then restart BotsTeam")
	ErrAccessibility = errors.New("macOS Accessibility permission is not granted to BotsTeam (System Settings → Privacy & Security → Accessibility), then retry")
	ErrUserActive    = errors.New("the user is using the mouse or keyboard right now and their input takes priority; nothing was sent. Wait (computer_action wait, about 2000 ms), take a new computer_screenshot and continue only once the user has stopped; use ask_user if unsure")
)

// UserIdleWindow: real user input this recent pauses standing-grant automation.
const UserIdleWindow = time.Second

// Runner transports one JSON request to the named helper; the real transport
// uses stdin so typed text never appears in process listings.
type Runner func(ctx context.Context, name string, request ...string) ([]byte, error)

func execRunner(ctx context.Context, name string, request ...string) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), name))
	cmd.Stdin = strings.NewReader(request[0])
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s failed: %w %s", name, err, msg)
	}
	return out, nil
}

// The native driver checks this exact main-display snapshot immediately before
// posting a pointer event. Width/height are Quartz points, not backing pixels.
type geometry struct {
	DisplayID     uint32  `json:"display_id"`
	Width         float64 `json:"width"`
	Height        float64 `json:"height"`
	PixelWidth    int     `json:"pixel_width"`
	PixelHeight   int     `json:"pixel_height"`
	Rotation      float64 `json:"rotation"`
	ForegroundPID int     `json:"foreground_pid"`
}
type frame struct {
	imageW, imageH int
	geometry
}

type Service struct {
	mu     sync.Mutex
	frames map[string]frame
	order  []string
	// prompted suppresses automatic requests; an explicit user retry may reopen the missing pane.
	prompted map[string]bool
	run      Runner
	goos     string
	// lastInput ends the most recent helper input on this shared desktop, any run.
	lastInput time.Time
	now       func() time.Time
}

func New() *Service { return newService(execRunner, runtime.GOOS) }

// NewWithRunner is for tests and alternate hosts; it never touches the real desktop by itself.
func NewWithRunner(run Runner, goos string) *Service {
	return newService(run, goos)
}

func newService(run Runner, goos string) *Service {
	return &Service{frames: map[string]frame{}, prompted: map[string]bool{}, run: run, goos: goos, now: time.Now}
}

type Status struct {
	Supported       bool `json:"supported"`
	ScreenRecording bool `json:"screen_recording"`
	Accessibility   bool `json:"accessibility"`
}

// Status never requests access or opens Settings.
func (s *Service) Status(ctx context.Context) (Status, error) {
	if s.goos != "darwin" {
		return Status{}, nil
	}
	return s.status(ctx, map[string]any{"op": "status"})
}

func (s *Service) RequestPermission(ctx context.Context, kind string) (Status, error) {
	return s.requestPermission(ctx, kind, false)
}

// RequestPermissionOnce handles a runtime permission miss without repeated dialogs.
func (s *Service) RequestPermissionOnce(ctx context.Context, kind string) (Status, error) {
	return s.requestPermission(ctx, kind, true)
}

func (s *Service) requestPermission(ctx context.Context, kind string, once bool) (Status, error) {
	if kind != "screen" && kind != "accessibility" {
		return Status{}, errors.New("permission must be screen or accessibility")
	}
	if s.goos != "darwin" {
		return Status{}, ErrUnsupported
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	first := !s.prompted[kind]
	if once && !first {
		return s.Status(ctx)
	}
	// An interrupted response may already have shown a consent dialog.
	s.prompted[kind] = true
	return s.status(ctx, map[string]any{"op": "request", "kind": kind, "prompt": first})
}

func (s *Service) status(ctx context.Context, payload map[string]any) (Status, error) {
	var v struct {
		Supported *bool `json:"supported"`
		Screen    *bool `json:"screen_recording"`
		AX        *bool `json:"accessibility"`
	}
	if err := s.helper(ctx, payload, &v); err != nil {
		return Status{}, err
	}
	if v.Supported == nil || !*v.Supported || v.Screen == nil || v.AX == nil {
		return Status{}, errors.New("incomplete native permission status")
	}
	return Status{true, *v.Screen, *v.AX}, nil
}

var errGeometry = errors.New("main display changed; take a new computer_screenshot")
var errFocus = errors.New("input target changed or cannot be verified; use open_app for the intended app and take a new computer_screenshot; do not replay the input")

func (s *Service) helper(ctx context.Context, payload map[string]any, dest any) error {
	arg, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return err
	}
	out, err := s.run(ctx, helperName, string(arg))
	if err != nil {
		return err
	}
	var reply struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return fmt.Errorf("invalid native helper response: %w", err)
	}
	if !reply.OK {
		switch reply.Error {
		case "screen":
			return ErrScreenCapture
		case "accessibility":
			return ErrAccessibility
		case "geometry":
			return errGeometry
		case "focus":
			return errFocus
		case "protected":
			return errors.New("input to BotsTeam or a system approval interface is prohibited; ask the user to handle approvals")
		case "user_active":
			return ErrUserActive
		}
		return fmt.Errorf("native helper failed: %.200s", reply.Error)
	}
	if dest != nil {
		return json.Unmarshal(out, dest)
	}
	return nil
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
	// Discard any older frame even if this capture fails. Retain only geometry,
	// never the screenshot itself.
	s.forget(runID)
	var reply struct {
		Geometry geometry `json:"geometry"`
		JPEG     []byte   `json:"jpeg"`
		AX       *bool    `json:"accessibility"`
	}
	if err := s.helper(ctx, map[string]any{"op": "capture", "max_edge": MaxImageEdge}, &reply); err != nil {
		return nil, err
	}
	g := reply.Geometry
	if g.ForegroundPID <= 0 || g.DisplayID == 0 || g.Width <= 0 || g.Height <= 0 || g.PixelWidth <= 0 || g.PixelHeight <= 0 || reply.AX == nil {
		return nil, errors.New("incomplete native capture geometry")
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(reply.JPEG))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageEdge || cfg.Height > MaxImageEdge {
		return nil, errors.New("invalid native screenshot JPEG")
	}
	s.remember(runID, frame{cfg.Width, cfg.Height, g})
	return &Screenshot{Data: reply.JPEG, MimeType: "image/jpeg", Width: cfg.Width, Height: cfg.Height, ScreenWidth: g.Width, ScreenHeight: g.Height, Accessibility: *reply.AX}, nil
}

func (s *Service) forget(runID string) {
	delete(s.frames, runID)
	for i, id := range s.order {
		if id == runID {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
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
		if a.X == nil || a.Y == nil || (a.DX == 0 && a.DY == 0) || a.DX < -50 || a.DX > 50 || a.DY < -50 || a.DY > 50 {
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

// Only pointer actions depend on a screenshot's coordinate space.
func (a Action) needsPointer() bool {
	switch a.Action {
	case "click", "double_click", "right_click", "move", "drag", "scroll":
		return true
	}
	return false
}

// ActOptions: YieldToUser is set when no person approved this specific action
// (a standing grant), so live user input must win over automation.
type ActOptions struct{ YieldToUser bool }

func (s *Service) Act(ctx context.Context, runID string, a Action, opts ...ActOptions) (map[string]any, error) {
	if s.goos != "darwin" {
		return nil, ErrUnsupported
	}
	if _, err := a.Describe(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.Action == "wait" {
		timer := time.NewTimer(time.Duration(a.MS) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return map[string]any{"ok": true}, nil
		}
	}
	payload := map[string]any{}
	if len(opts) > 0 && opts[0].YieldToUser {
		payload["user_idle_ms"] = UserIdleWindow.Milliseconds()
		if !s.lastInput.IsZero() {
			payload["own_input_ago_ms"] = max(0, s.now().Sub(s.lastInput).Milliseconds())
		}
	}
	f, observed := s.frames[runID]
	if a.Action == "open_app" {
		s.forget(runID) // even an uncertain activation requires a fresh observation
	} else {
		if !observed {
			return nil, ErrNoScreenshot
		}
		payload["geometry"] = f.geometry
	}
	if a.needsPointer() {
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
		payload["op"], payload["text"] = "type", a.Text
	case "open_app":
		payload["op"], payload["app"] = "open_app", a.App
	}
	err := s.helper(ctx, payload, nil)
	if !errors.Is(err, ErrUserActive) {
		s.lastInput = s.now()
	}
	if err != nil {
		s.forget(runID)
		return nil, err // delivery may be uncertain; never retry input
	}
	return map[string]any{"ok": true, "note": "Input was submitted; take a new computer_screenshot to verify the effect. Submission is not proof of success."}, nil
}

func (f frame) toPoints(x, y float64) (float64, float64, error) {
	if !(x >= 0 && y >= 0 && x < float64(f.imageW) && y < float64(f.imageH)) {
		return 0, 0, fmt.Errorf("coordinate (%.0f, %.0f) is outside the %dx%d screenshot", x, y, f.imageW, f.imageH)
	}
	return x * f.Width / float64(f.imageW), y * f.Height / float64(f.imageH), nil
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
