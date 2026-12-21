package piruntime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestModelPreferencesPersistAndAreExposedWithoutGuessing(t *testing.T) {
	dir := t.TempDir()
	var model piruntime.ModelSpec
	raw := `{"id":"one","reasoning":true,"contextWindow":262144,"maxTokens":16384,"thinkingLevelMap":{"off":"off","minimal":null,"low":"low","medium":null,"high":"high","xhigh":null,"max":null},"botsteam":{"thinkingLevel":"high"},"compat":{"supportsDeveloperRole":false}}`
	if err := json.Unmarshal([]byte(raw), &model); err != nil {
		t.Fatal(err)
	}
	if err := piruntime.ValidateModelSpecs([]piruntime.ModelSpec{model}); err != nil {
		t.Fatal(err)
	}
	file := piruntime.ModelsFile{Providers: map[string]piruntime.ProviderConfig{"test": {API: "openai-completions", BaseURL: "http://127.0.0.1:9/v1", APIKey: "dummy", Models: []piruntime.ModelSpec{model}}}}
	if err := piruntime.WriteModelsFile(dir, file); err != nil {
		t.Fatal(err)
	}
	models, err := piruntime.ListModels(dir)
	if err != nil || len(models) != 1 {
		t.Fatal(models, err)
	}
	if models[0].DefaultThinkingLevel != "high" || models[0].ContextWindow != 262144 || models[0].MaxTokens != 16384 || !reflect.DeepEqual(models[0].SupportedThinkingLevels, []string{"off", "low", "high"}) {
		t.Fatalf("preferences lost: %+v", models[0])
	}
}

func TestBundledPiReadsPerModelCapabilitiesAndAppPreferences(t *testing.T) {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH to verify the bundled engine")
	}
	dir, work := t.TempDir(), t.TempDir()
	raw := `{"providers":{"fixture":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"not-a-real-key","models":[{"id":"per-model","reasoning":true,"contextWindow":262144,"maxTokens":16384,"thinkingLevelMap":{"off":"off","minimal":null,"low":"low","medium":null,"high":"high","xhigh":null,"max":null},"botsteam":{"thinkingLevel":"high"}}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"cacheWarming":"off"}`), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := piruntime.NewClient(piruntime.Config{PiPath: pi, AgentDir: dir, WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	effective, err := client.SetModelAndThinking(ctx, "fixture", "per-model", "high")
	if err != nil {
		t.Fatal(err)
	}
	if effective.ThinkingLevel != "high" || effective.Clamped || !reflect.DeepEqual(effective.Supported, []string{"off", "low", "high"}) {
		t.Fatalf("native thinking configuration mismatch: %+v", effective)
	}
	state, err := client.GetState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.Model.ContextWindow != 262144 || state.Model.MaxTokens != 16384 {
		t.Fatalf("native model context mismatch: %+v", state.Model)
	}
}

func TestBundledPiUsesPublishedAutomaticCapacityAndPreservesOverrides(t *testing.T) {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH")
	}
	dir, work := t.TempDir(), t.TempDir()
	raw := `{"providers":{"catalog-auto":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"fixture","models":[{"id":"gpt-6.1-sol","reasoning":false,"botsteam":{"capacityDefaults":{"contextWindow":272000,"maxTokens":8192,"source":"pi-native"},"thinkingLevel":"off","future":true},"compat":{"supportsDeveloperRole":false}}]},"catalog-manual":{"api":"openai-completions","baseUrl":"http://127.0.0.1:9/v1","apiKey":"fixture","models":[{"id":"gpt-6.1-sol","contextWindow":500000,"maxTokens":64000}]}}}`
	path := filepath.Join(dir, "models.json")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"cacheWarming":"off"}`), 0600)
	models, err := piruntime.ListModels(dir)
	if err != nil || len(models) != 2 {
		t.Fatal(models, err)
	}
	if models[0].ContextWindow != 1050000 || models[0].MaxTokens != 128000 || models[0].Reasoning || !models[1].Reasoning || models[1].ContextWindow != 500000 {
		t.Fatal(models)
	}
	c, err := piruntime.NewClient(piruntime.Config{PiPath: pi, AgentDir: dir, WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err = c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		provider, thinking string
		context, output    int
		reasoning          bool
	}{{"catalog-auto", "off", 1050000, 128000, false}, {"catalog-manual", "medium", 500000, 64000, true}} {
		if _, err = c.SetModelAndThinking(ctx, check.provider, "gpt-6.1-sol", check.thinking); err != nil {
			t.Fatal(err)
		}
		state, err := c.GetState(ctx)
		if err != nil || state.Model.ContextWindow != check.context || state.Model.MaxTokens != check.output || state.Model.Reasoning != check.reasoning || state.ThinkingLevel != check.thinking {
			t.Fatal(state, err)
		}
	}
	if current, _ := os.ReadFile(path); string(current) != raw {
		t.Fatal("source models.json modified")
	}
}

func TestThinkingPreferenceOrder(t *testing.T) {
	for _, tc := range []struct {
		levels                     []string
		requested, preferred, want string
	}{
		{[]string{"off", "high", "medium"}, "off", "medium", "off"},
		{[]string{"low", "high", "medium"}, "off", "high", "high"},
		{[]string{"low", "medium"}, "max", "off", "medium"},
		{[]string{"off", "low", "high"}, "", "", "low"},
		{[]string{"off"}, "high", "high", "off"},
	} {
		m := piruntime.ModelInfo{SupportedThinkingLevels: tc.levels, DefaultThinkingLevel: tc.preferred}
		if got := m.ResolveThinking(tc.requested); got != tc.want {
			t.Fatalf("%+v: %q", tc, got)
		}
	}
}
