package api

import (
	"encoding/json"
	"testing"

	"botsteam/internal/sshmcp"
)

func TestACPBrowserResultAndOrigin(t *testing.T) {
	shot := browserMCPResult(json.RawMessage(`{"ok":true,"image_base64":"aGk=","mime_type":"image/png","width":3}`))
	image, ok := shot.(sshmcp.BrowserImage)
	if !ok || image.Data != "aGk=" || image.MimeType != "image/png" {
		t.Fatalf("screenshot = %#v", shot)
	}
	meta, _ := json.Marshal(image.Meta)
	if string(meta) != `{"mime_type":"image/png","ok":true,"width":3}` {
		t.Fatalf("meta = %s", meta)
	}
	plain := json.RawMessage(`{"ok":true,"snapshot":"x"}`)
	if got, ok := browserMCPResult(plain).(json.RawMessage); !ok || string(got) != string(plain) {
		t.Fatalf("plain result changed: %#v", got)
	}
	for base, want := range map[string]string{"http://127.0.0.1:8080": "127.0.0.1:8080", "http://127.0.0.1:8080/": "127.0.0.1:8080", "https://x.test": "", "http://127.0.0.1:8080/api": "", "": ""} {
		if got := appBrowserHost(base); got != want {
			t.Errorf("%q: %q, want %q", base, got, want)
		}
	}
}
