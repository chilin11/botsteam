package piruntime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// Real bundled Pi and an isolated fake model: queueing is distinct from
// consuming the message in a later model request.
func TestBundledPiSteerReachesCurrentRun(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled Pi unavailable")
	}
	started, release, bodies := make(chan struct{}), make(chan struct{}), make(chan string, 4)
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies <- string(body)
		n := count.Add(1)
		if n == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, part := range []map[string]any{{"role": "assistant", "content": fmt.Sprintf("answer-%d", n)}, {}} {
			var reason any
			if len(part) == 0 {
				reason = "stop"
			}
			b, _ := json.Marshal(map[string]any{"id": "fixture", "object": "chat.completion.chunk", "created": 1, "model": "m", "choices": []any{map[string]any{"index": 0, "delta": part, "finish_reason": reason}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	dir := t.TempDir()
	agent := filepath.Join(dir, "agent")
	if err := os.MkdirAll(agent, 0700); err != nil {
		t.Fatal(err)
	}
	models, _ := json.Marshal(map[string]any{"providers": map[string]any{"p": map[string]any{"api": "openai-completions", "baseUrl": server.URL + "/v1", "apiKey": "test", "models": []any{map[string]any{"id": "m", "input": []string{"text"}, "contextWindow": 32768, "maxTokens": 4096}}}}})
	if err := os.WriteFile(filepath.Join(agent, "models.json"), models, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, WorkDir: dir, AgentDir: agent, ProviderID: "p", ModelID: "m", ThinkingLevel: "off", Env: map[string]string{"PI_OFFLINE": "1", "PI_TELEMETRY": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.Steer(ctx, "too early"); err == nil {
		t.Fatal("accepted steer before prompt")
	}
	if _, err := client.Prompt(ctx, "original request"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := client.Steer(ctx, "change direction"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := client.FinalResult(ctx); err != nil {
		t.Fatal(err)
	}
	first := <-bodies
	var second string
	select {
	case second = <-bodies:
	case <-ctx.Done():
		t.Fatal("no model request after queued steering")
	}
	if !strings.Contains(first, "original request") || !strings.Contains(second, "original request") || !strings.Contains(second, "change direction") {
		t.Fatalf("steer absent from actual next model request: first=%s second=%s", first, second)
	}
	if err := client.Steer(ctx, "too late"); err == nil {
		t.Fatal("accepted steer after settled")
	}
}
