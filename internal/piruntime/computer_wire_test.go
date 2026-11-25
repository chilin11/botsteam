package piruntime_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Run the bundled extension and inspect the actual next provider request. The
// fixture image is generated locally; this test never reads the host screen.
func TestComputerUsePiWire(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local macOS tools only")
	}
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control.ts")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 8, 4)), nil); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(jpg.Bytes())
	for _, vision := range []bool{true, false} {
		t.Run(fmt.Sprintf("vision_%t", vision), func(t *testing.T) {
			var captures, turns atomic.Int32
			bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path != "/tool" {
					fmt.Fprint(w, `{"ok":true}`)
					return
				}
				var call struct {
					Name string `json:"name"`
				}
				if json.NewDecoder(r.Body).Decode(&call) != nil || call.Name != "computer_screenshot" {
					t.Error("unexpected desktop request")
					http.Error(w, "invalid", 400)
					return
				}
				captures.Add(1)
				json.NewEncoder(w).Encode(map[string]any{"image_base64": encoded, "mime_type": "image/jpeg", "width": 8, "height": 4})
			}))
			defer bridge.Close()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct{ Messages json.RawMessage }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				emit := func(delta any, reason any) {
					chunk, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "model": "m", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}})
					fmt.Fprintf(w, "data: %s\n\n", chunk)
				}
				if turns.Add(1) == 1 {
					emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "shot", "type": "function", "function": map[string]any{"name": "computer_screenshot", "arguments": "{}"}}}}, nil)
					emit(map[string]any{}, "tool_calls")
				} else {
					wire := string(body.Messages)
					if vision {
						if !strings.Contains(wire, "data:image/jpeg;base64,"+encoded) || !strings.Contains(wire, `"image_url"`) {
							t.Error("fixture JPEG did not reach model as an image")
						}
					} else if !strings.Contains(wire, "needs a model with image input") || strings.Contains(wire, "data:image/") {
						t.Error("missing text-only refusal")
					}
					emit(map[string]any{"role": "assistant", "content": "done"}, nil)
					emit(map[string]any{}, "stop")
				}
				fmt.Fprint(w, "data: [DONE]\n\n")
			}))
			defer upstream.Close()
			dir := t.TempDir()
			agent := filepath.Join(dir, "agent")
			if err := os.Mkdir(agent, 0700); err != nil {
				t.Fatal(err)
			}
			input := `["text"]`
			if vision {
				input = `["text","image"]`
			}
			models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"offline","models":[{"id":"m","input":%s,"contextWindow":32768,"maxTokens":1024}]}}}`, upstream.URL+"/v1", input)
			if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
				t.Fatal(err)
			}
			c, err := piruntime.NewClient(piruntime.Config{PiPath: pi, ExtensionPath: extension, AgentDir: agent, WorkDir: dir, ProviderID: "fixture", ModelID: "m", ThinkingLevel: "off", Env: map[string]string{"HOME": dir, "PI_OFFLINE": "1", "PI_TELEMETRY": "0", "BOTSTEAM_BRIDGE_URL": bridge.URL, "BOTSTEAM_RUN_TOKEN": "fixture", "BOTSTEAM_TOOL_CAPABILITIES": `["computer"]`}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err = c.Start(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err = c.Prompt(ctx, "Observe the fixture."); err != nil {
				t.Fatal(err)
			}
			if err = c.WaitSettled(ctx); err != nil {
				t.Fatal(err)
			}
			want := int32(0)
			if vision {
				want = 1
			}
			if turns.Load() != 2 || captures.Load() != want {
				t.Fatalf("turns=%d captures=%d", turns.Load(), captures.Load())
			}
		})
	}
}
