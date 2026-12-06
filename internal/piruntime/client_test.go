package piruntime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestPiClient_ModelAndThinkingReadback(t *testing.T) {
	piPath := piruntime.ResolvePiPath()
	if _, err := os.Stat(piPath); err != nil {
		t.Skipf("pi binary not available at %s, skipping test", piPath)
	}

	tmpDir := t.TempDir()
	agentDir := filepath.Join(tmpDir, "agent")
	workDir := filepath.Join(tmpDir, "work")
	_ = os.MkdirAll(agentDir, 0755)
	_ = os.MkdirAll(workDir, 0755)

	// Create test-only metadata models (no actual API key or real network requests)
	modelsContent := map[string]any{
		"providers": map[string]any{
			"test-provider": map[string]any{
				"baseUrl": "http://127.0.0.1:9/v1",
				"api":     "openai-completions",
				"apiKey":  "test-dummy-key",
				"models": []map[string]any{
					{
						"id":            "test-reasoning",
						"name":          "Test Reasoning Model",
						"reasoning":     true,
						"contextWindow": 32768,
						"maxTokens":     4096,
					},
					{
						"id":            "test-plain",
						"name":          "Test Plain Model",
						"reasoning":     false,
						"contextWindow": 32768,
						"maxTokens":     4096,
					},
				},
			},
		},
	}
	b, _ := json.Marshal(modelsContent)
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), b, 0644); err != nil {
		t.Fatalf("write models.json: %v", err)
	}

	// Disable auto telemetry/cache warming in settings.json
	settingsContent := map[string]any{
		"cacheWarming":           "off",
		"enableInstallTelemetry": false,
		"defaultProvider":        "test-provider",
		"defaultModel":           "test-plain",
	}
	sb, _ := json.Marshal(settingsContent)
	_ = os.WriteFile(filepath.Join(agentDir, "settings.json"), sb, 0644)

	cfg := piruntime.Config{
		PiPath:   piPath,
		WorkDir:  workDir,
		AgentDir: agentDir,
	}

	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer client.Close()

	// 1. Verify models listed
	models, err := client.GetAvailableModels(ctx)
	if err != nil {
		t.Fatalf("GetAvailableModels failed: %v", err)
	}
	foundReasoning := false
	for _, m := range models {
		if m.ID == "test-reasoning" {
			foundReasoning = true
			break
		}
	}
	if !foundReasoning {
		t.Fatalf("expected test-reasoning in available models: %+v", models)
	}

	// 2. Configure reasoning model with thinking = high (supported)
	effA, err := client.SetModelAndThinking(ctx, "test-provider", "test-reasoning", "high")
	if err != nil {
		t.Fatalf("SetModelAndThinking (reasoning) failed: %v", err)
	}
	if effA.ThinkingLevel != "high" {
		t.Errorf("expected thinkingLevel high, got %s", effA.ThinkingLevel)
	}
	if effA.Clamped {
		t.Errorf("expected not clamped for reasoning model")
	}

	// 3. Configure plain model with thinking = high (unsupported -> clamped to off)
	effB, err := client.SetModelAndThinking(ctx, "test-provider", "test-plain", "high")
	if err != nil {
		t.Fatalf("SetModelAndThinking (plain) failed: %v", err)
	}
	if effB.ThinkingLevel != "off" {
		t.Errorf("expected plain model to have thinkingLevel off, got %s", effB.ThinkingLevel)
	}
	if !effB.Clamped {
		t.Errorf("expected Clamped=true when requested high on plain model")
	}

	// 4. State readback check
	st, err := client.GetState(ctx)
	if err != nil {
		t.Fatalf("GetState failed: %v", err)
	}
	if st.Model.ID != "test-plain" || st.ThinkingLevel != "off" {
		t.Errorf("state mismatch: %+v", st)
	}

	// 5. Session Stats check
	stats, err := client.GetSessionStats(ctx)
	if err != nil {
		t.Logf("GetSessionStats returned: %v (expected if mock engine does not simulate stats)", err)
	} else if stats != nil {
		t.Logf("GetSessionStats returned total tokens: %d", stats.Tokens.Total)
	}
}

// Explicit -import-provider path: copy a models.json into the private agent dir.
func TestImportProviders(t *testing.T) {
	source := filepath.Join(t.TempDir(), "models.json")
	fixture := `{"providers":{"fixture":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"dummy","models":[{"id":"fixture-model","name":"Fixture"}]}}}`
	if err := os.WriteFile(source, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := piruntime.ImportProviders(source, target); err != nil {
		t.Fatal(err)
	}
	models, err := piruntime.ListModels(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Provider != "fixture" || models[0].ID != "fixture-model" {
		t.Fatalf("unexpected provider import: %+v", models)
	}
}
func TestPiClient_ExtensionRPCAndAutoCompactionToggle(t *testing.T) {
	piPath := piruntime.ResolvePiPath()
	if _, err := os.Stat(piPath); err != nil {
		t.Skipf("pi binary not available at %s, skipping test", piPath)
	}

	extPath, err := filepath.Abs("../../resources/extensions/control.ts")
	if err != nil {
		t.Fatalf("resolve control.ts failed: %v", err)
	}
	if _, err := os.Stat(extPath); err != nil {
		t.Skipf("control.ts not found at %s, skipping", extPath)
	}

	tmpDir := t.TempDir()
	agentDir := filepath.Join(tmpDir, "agent")
	workDir := filepath.Join(tmpDir, "work")
	_ = os.MkdirAll(agentDir, 0755)
	_ = os.MkdirAll(workDir, 0755)

	cfg := piruntime.Config{
		PiPath:        piPath,
		WorkDir:       workDir,
		AgentDir:      agentDir,
		ExtensionPath: extPath,
		Env: map[string]string{
			"BOTSTEAM_BRIDGE_URL": "http://127.0.0.1:9999",
			"BOTSTEAM_RUN_TOKEN":  "test-mock-token",
		},
	}

	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer client.Close()

	// 1. Verify Extension loaded and State readable
	st, err := client.GetState(ctx)
	if err != nil {
		t.Fatalf("GetState with extension failed: %v", err)
	}
	t.Logf("State with extension: session=%s, autoCompact=%v", st.SessionID, st.AutoCompactionEnabled)

	// 2. Test SetAutoCompaction
	if err := client.SetAutoCompaction(ctx, false); err != nil {
		t.Fatalf("SetAutoCompaction(false) failed: %v", err)
	}
	st2, err := client.GetState(ctx)
	if err != nil {
		t.Fatalf("GetState after SetAutoCompaction failed: %v", err)
	}
	if st2.AutoCompactionEnabled {
		t.Errorf("expected autoCompactionEnabled=false, got true")
	}

	if err := client.SetAutoCompaction(ctx, true); err != nil {
		t.Fatalf("SetAutoCompaction(true) failed: %v", err)
	}
	st3, err := client.GetState(ctx)
	if err != nil {
		t.Fatalf("GetState after SetAutoCompaction true failed: %v", err)
	}
	if !st3.AutoCompactionEnabled {
		t.Errorf("expected autoCompactionEnabled=true, got false")
	}

	// 3. Test Available Thinking Levels
	levels, err := client.GetAvailableThinkingLevels(ctx)
	if err != nil {
		t.Fatalf("GetAvailableThinkingLevels failed: %v", err)
	}
	t.Logf("Available thinking levels: %v", levels)
	if len(levels) == 0 {
		t.Errorf("expected non-empty thinking levels")
	}
}
