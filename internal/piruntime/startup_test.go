package piruntime_test

import (
	"botsteam/internal/piruntime"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"cacheWarming":"off","enableInstallTelemetry":false}`), 0600); err != nil {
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
			want := "high"
			if requested == "medium" {
				want = "off"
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
