package browserhost

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"regexp"
	"strings"
)

type Input struct {
	Action     string          `json:"action"`
	URL        string          `json:"url,omitempty"`
	UID        string          `json:"uid,omitempty"`
	Text       string          `json:"text"` // preserve empty fill strings in the host command
	Expression string          `json:"expression,omitempty"`
	FullPage   bool            `json:"fullPage,omitempty"`
	Limit      int             `json:"limit,omitempty"`
	Method     string          `json:"method,omitempty"`
	Params     json.RawMessage `json:"params,omitempty"`
	SnapshotID string          `json:"snapshot_id,omitempty"`
	Key        string          `json:"key,omitempty"`
}

var scopePattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var uidPattern = regexp.MustCompile(`^e[1-9][0-9]{0,6}$`)
var snapshotPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ValidScope(s string) bool { return scopePattern.MatchString(s) }

// Matches PI-Desktop's CDP allowlist except Page.bringToFront: Botsteam's
// automated Browser is background-only, including raw CDP calls.
var cdpMethods = map[string]bool{
	"Page.enable": true, "Page.reload": true, "Page.captureScreenshot": true, "Page.getLayoutMetrics": true,
	"DOM.enable": true, "DOM.getDocument": true, "DOM.querySelector": true, "DOM.querySelectorAll": true,
	"DOM.getBoxModel": true, "DOM.describeNode": true, "DOM.scrollIntoViewIfNeeded": true, "DOM.getOuterHTML": true, "DOM.getAttributes": true,
	"Runtime.enable": true, "Runtime.evaluate": true, "Runtime.callFunctionOn": true, "Runtime.getProperties": true, "Runtime.awaitPromise": true,
	"Input.dispatchMouseEvent": true, "Input.dispatchKeyEvent": true, "Input.insertText": true,
	"Accessibility.enable": true, "Accessibility.getFullAXTree": true, "Accessibility.getPartialAXTree": true, "Console.enable": true,
}

func ValidateURL(raw string) error {
	if raw == "about:blank" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || strings.ContainsAny(raw, "\x00\r\n\t") || u == nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("Browser navigate requires an http(s) URL or about:blank; file/data/javascript URLs and credentials are not allowed")
	}
	return nil
}
func (in Input) Capability() string {
	switch in.Action {
	case "snapshot", "screenshot", "console":
		return "browser_observe"
	default:
		return "browser_control"
	}
}

// Normalize drops harmless option fields that do not apply to the action.
// Models often send limit with snapshot (to bound nodes) or fullPage with
// non-screenshot actions; rejecting those wasted whole turns. Fields that
// change behavior (url/text/expression/cdp/uid) still fail in Validate.
func (in *Input) Normalize() {
	if in.Action != "console" {
		in.Limit = 0
	}
	if in.Action != "screenshot" {
		in.FullPage = false
	}
}
func (in Input) Validate() error {
	if len(in.Text) > 64<<10 || len(in.Expression) > 64<<10 || len(in.Params) > 64<<10 || len(in.URL) > 4096 || len(in.UID) > 32 || len(in.SnapshotID) > 128 {
		return errors.New("Browser input exceeds size limit")
	}
	switch in.Action {
	case "navigate":
		if err := ValidateURL(in.URL); err != nil {
			return err
		}
	case "snapshot", "screenshot", "back", "forward", "reload":
	case "console":
		if in.Limit < 0 || in.Limit > 100 {
			return errors.New("Browser console limit must be 1-100 (or omitted)")
		}
	case "click", "fill":
		if !uidPattern.MatchString(in.UID) || !snapshotPattern.MatchString(in.SnapshotID) {
			return errors.New("Browser click/fill require a real uid and snapshot_id from the latest snapshot")
		}
	case "press":
		if in.Key == "" || len(in.Key) > 32 || strings.ContainsFunc(in.Key, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return errors.New("Browser press requires key, e.g. Enter, Tab, Escape, ArrowDown or Control+k")
		}
		if (in.UID != "" || in.SnapshotID != "") && (!uidPattern.MatchString(in.UID) || !snapshotPattern.MatchString(in.SnapshotID)) {
			return errors.New("Browser press with uid requires both uid and snapshot_id from the latest snapshot")
		}
	case "evaluate":
		if strings.TrimSpace(in.Expression) == "" {
			return errors.New("Browser evaluate requires expression")
		}
	case "cdp":
		if !cdpMethods[in.Method] {
			return errors.New("Browser CDP method is not allowed")
		}
		if len(in.Params) > 0 {
			var params map[string]json.RawMessage
			if json.Unmarshal(in.Params, &params) != nil || params == nil {
				return errors.New("Browser CDP params must be an object")
			}
		}
	default:
		return errors.New("unknown Browser action")
	}
	if in.Action != "navigate" && in.URL != "" || in.Action != "fill" && in.Text != "" || in.Action != "evaluate" && in.Expression != "" || in.Action != "console" && in.Limit != 0 || in.Action != "screenshot" && in.FullPage || in.Action != "cdp" && (in.Method != "" || len(in.Params) > 0) || in.Action != "click" && in.Action != "fill" && in.Action != "press" && (in.UID != "" || in.SnapshotID != "") || in.Action != "press" && in.Key != "" {
		return errors.New("Browser input contains fields for another action")
	}
	return nil
}
func validateResult(in Input, raw json.RawMessage) error {
	fail := errors.New("Browser host returned invalid or oversized result")
	if len(raw) == 0 || len(raw) > MaxResultBytes {
		return fail
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return fail
	}
	imageAction := in.Action == "screenshot" || in.Action == "cdp" && in.Method == "Page.captureScreenshot"
	if imageAction {
		var shot struct {
			Data   string `json:"image_base64"`
			Mime   string `json:"mime_type"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}
		if json.Unmarshal(raw, &shot) != nil || len(shot.Data) == 0 || len(shot.Data) > 6<<20 || (shot.Mime != "image/jpeg" && shot.Mime != "image/png") {
			return fail
		}
		data, err := base64.StdEncoding.DecodeString(shot.Data)
		if err != nil {
			return fail
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != shot.Width || cfg.Height != shot.Height || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 2048 || cfg.Height > 2048 || "image/"+format != shot.Mime {
			return fail
		}
		delete(obj, "image_base64")
		meta, _ := json.Marshal(obj)
		if len(meta) > 16<<10 {
			return fail
		}
	} else {
		if len(raw) > 256<<10 {
			return fail
		}
		if _, exists := obj["image_base64"]; exists {
			return fail
		}
		if in.Action == "evaluate" || in.Action == "cdp" && strings.HasPrefix(in.Method, "Runtime.") {
			if len(raw) > 64<<10 {
				return fail
			}
		}
	}
	if in.Action == "snapshot" {
		var id string
		if json.Unmarshal(obj["snapshot_id"], &id) != nil || !snapshotPattern.MatchString(id) {
			return fail
		}
	}
	if in.Action == "console" {
		var messages []json.RawMessage
		if json.Unmarshal(obj["messages"], &messages) != nil || len(messages) > 100 || (in.Limit > 0 && len(messages) > in.Limit) {
			return fail
		}
	}
	return nil
}
