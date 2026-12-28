package piruntime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestBundledPiStartupConfirmsNativeCapabilitiesAndCompaction(t *testing.T) {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH for native readback")
	}
	dir := t.TempDir()
	models := `{"providers":{"fixture":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"local-no-inference","models":[{"id":"startup","reasoning":true,"contextWindow":128000,"maxTokens":16384,"thinkingLevelMap":{"off":"off","minimal":null,"low":"low","medium":null,"high":"high","xhigh":null,"max":null}}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"cacheWarming":"off"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, requested := range []string{"high", "medium"} {
		t.Run(requested, func(t *testing.T) {
			enabled := requested == "high"
			c, err := piruntime.NewClient(piruntime.Config{PiPath: pi, AgentDir: dir, WorkDir: t.TempDir(), ProviderID: "fixture", ModelID: "startup", ThinkingLevel: requested, AutoCompaction: &enabled})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := c.Start(ctx); err != nil {
				t.Fatal(err)
			}
			effective, err := c.ConfirmStartup(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if effective.ContextWindow != 128000 {
				t.Fatalf("missing confirmed context window: %+v", effective)
			}
			raw, err := json.Marshal(effective)
			if err != nil || strings.Contains(string(raw), "128000") {
				t.Fatalf("internal capacity exposed: %s %v", raw, err)
			}
			want := "high"
			if requested == "medium" {
				want = "low"
			}
			if effective.ModelID != "startup" || effective.ProviderID != "fixture" || effective.ThinkingLevel != want || effective.Clamped != (requested != want) {
				t.Fatalf("unconfirmed startup: %+v", effective)
			}
			state, err := c.GetState(ctx)
			if err != nil || state.AutoCompactionEnabled != enabled {
				t.Fatalf("compaction mismatch: %+v %v", state, err)
			}
		})
	}
}

// v1.11.0 packages/ai/src/providers/data/{openai,openai-codex}.json:
// both exclude off. Codex accepts minimal as a local alias for wire low.
func TestAstraThinkingWithoutOff(t *testing.T) {
	for _, tc := range []struct{ name, min, want string }{{"responses", "null", "low"}, {"codex", `"low"`, "minimal"}} {
		t.Run(tc.name, func(t *testing.T) {
			model := `{"id":"gpt-6.3-astra","reasoning":true,"thinkingLevelMap":{"off":null,"minimal":` + tc.min + `,"low":"low","medium":"medium","high":"high","xhigh":"xhigh","max":"max"}}`
			var spec piruntime.ModelSpec
			if err := json.Unmarshal([]byte(model), &spec); err != nil {
				t.Fatal(err)
			}
			if err := piruntime.ValidateModelSpecs([]piruntime.ModelSpec{spec}); err != nil {
				t.Fatal(err)
			}
			levels := spec.SupportedThinking()
			if levels[0] != tc.want || slices.Contains(levels, "off") {
				t.Fatal(levels)
			}
			pi := os.Getenv("BOTSTEAM_PI_PATH")
			if pi == "" {
				t.Skip("set BOTSTEAM_PI_PATH for native Astra readback")
			}
			dir := t.TempDir()
			config := `{"providers":{"fixture":{"api":"openai-responses","baseUrl":"http://127.0.0.1:9/v1","apiKey":"offline-test","models":[` + model + `]}}}`
			if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			c, err := piruntime.NewClient(piruntime.Config{PiPath: pi, AgentDir: dir, WorkDir: t.TempDir(), ProviderID: "fixture", ModelID: spec.ID, ThinkingLevel: "off", Env: map[string]string{"PI_OFFLINE": "1"}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			if err := c.Start(ctx); err != nil {
				t.Fatal(err)
			}
			got, err := c.ConfirmStartup(ctx)
			if err != nil || !got.Clamped || got.ThinkingLevel != "medium" || !slices.Equal(got.Supported, levels) {
				t.Fatal(got, err)
			}
			got, err = c.SetModelAndThinking(ctx, "fixture", spec.ID, "off")
			if err != nil || !got.Clamped || got.ThinkingLevel != "medium" {
				t.Fatal(got, err)
			}
		})
	}
}
