package piruntime_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Real Pi read -> release WASM image decoder -> loopback provider. This catches
// both a missing release companion and a custom model's missing input metadata.
// The model has no explicit input; only its exact published catalog ID enables it.
func TestBundledPiReadImageUsesReleaseAssetsAndCatalogInput(t *testing.T) {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH")
	}
	dir := t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.png"), encoded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	calls, imageSeen := 0, false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("unexpected local fixture request")
			http.Error(w, "invalid fixture request", 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		calls++
		for _, message := range body.Messages {
			var parts []struct {
				Type     string `json:"type"`
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			}
			if json.Unmarshal(message.Content, &parts) != nil {
				continue
			}
			for _, part := range parts {
				const prefix = "data:image/png;base64,"
				if part.Type != "image_url" || !strings.HasPrefix(part.ImageURL.URL, prefix) {
					continue
				}
				raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(part.ImageURL.URL, prefix))
				decoded, decodeErr := png.Decode(bytes.NewReader(raw))
				if err == nil && decodeErr == nil && decoded.Bounds().Dx() == 2 && decoded.Bounds().Dy() == 2 {
					imageSeen = true
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(delta any, reason any) {
			chunk := map[string]any{"id": "image-fixture", "object": "chat.completion.chunk", "created": 1, "model": "gpt-6.1-sol", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": reason}}}
			raw, _ := json.Marshal(chunk)
			fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		if calls == 1 {
			emit(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "read-image", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"fixture.png"}`}}}}, nil)
			emit(map[string]any{}, "tool_calls")
		} else {
			emit(map[string]any{"role": "assistant", "content": "Image fixture done."}, nil)
			emit(map[string]any{}, "stop")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	agent := filepath.Join(dir, "agent")
	if err := os.Mkdir(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"local-fixture","models":[{"id":"gpt-6.1-sol","reasoning":false}]}}}`, upstream.URL+"/v1")
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, AgentDir: agent, WorkDir: dir, ProviderID: "fixture", ModelID: "gpt-6.1-sol", ThinkingLevel: "off", Env: map[string]string{"HOME": dir, "PI_OFFLINE": "1", "PI_TELEMETRY": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Prompt(ctx, "Read fixture.png."); err == nil {
		err = client.WaitSettled(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 || !imageSeen {
		t.Fatalf("image omitted or extra requests: calls=%d image=%t", calls, imageSeen)
	}
}
