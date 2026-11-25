package piruntime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsGPTFastModel(t *testing.T) {
	allowed := []string{
		"gpt-5.4",
		"gpt-5.5",
		"gpt-5.3-codex",
		"gpt-6.2-astra",
		"GPT-6.2-SOL",
		"openai/gpt-5",
		"org/sub/gpt-4o-mini",
	}
	for _, id := range allowed {
		if !IsGPTFastModel(id) {
			t.Errorf("expected %q to be a GPT fast-eligible model", id)
		}
	}
	rejected := []string{
		"",
		"gpt-",
		"gpt-image",
		"gpt-image-1.5",
		"openai/gpt-image-2.5",
		"claude-opus-5-5",
		"gemini-4-neon-xhigh",
		"chatgpt-4o",
		"my-gpt-model",
		"gpt-5 extra",
		`openai\gpt-5`,
	}
	for _, id := range rejected {
		if IsGPTFastModel(id) {
			t.Errorf("expected %q to be rejected as non-GPT fast model", id)
		}
	}
}

func TestResolveFastMode(t *testing.T) {
	agent := t.TempDir()
	modelsJSON := `{
  "providers": {
    "cpa": {
      "api": "openai-responses",
      "baseUrl": "https://relay.invalid/v1",
      "apiKey": "k",
      "models": [
        {"id": "gpt-6.2-astra"},
        {"id": "gemini-4-neon-xhigh"},
        {"id": "gpt-5-chat-override", "api": "openai-completions"}
      ]
    },
    "chat-only": {
      "api": "openai-completions",
      "baseUrl": "https://chat.invalid/v1",
      "apiKey": "k",
      "models": [
        {"id": "gpt-6.2-sol"},
        {"id": "gpt-6.2-resp", "api": "openai-responses"}
      ]
    },
    "claude": {
      "api": "anthropic-messages",
      "baseUrl": "https://claude.invalid",
      "apiKey": "k",
      "models": [{"id": "claude-opus-5-5"}]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(modelsJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agent, "auth.json"), []byte(`{"openai-codex":{"type":"oauth","access":"a","refresh":"r","expires":9999999999999}}`), 0600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name              string
		provider, model   string
		enabled           bool
		wantGPT, wantSupp bool
		wantActive        bool
		wantWire          string
	}{
		{"gpt responses on", "cpa", "gpt-6.2-astra", true, true, true, true, "priority"},
		{"gpt responses off", "cpa", "gpt-6.2-astra", false, true, true, false, ""},
		{"manual gpt on responses provider", "cpa", "gpt-5.5", true, true, true, true, "priority"},
		{"gemini on responses provider", "cpa", "gemini-4-neon-xhigh", true, false, false, false, ""},
		{"gpt model api override to completions", "cpa", "gpt-5-chat-override", true, true, false, false, ""},
		{"gpt on completions provider", "chat-only", "gpt-6.2-sol", true, true, false, false, ""},
		{"gpt model api override to responses", "chat-only", "gpt-6.2-resp", true, true, true, true, "priority"},
		{"claude on anthropic", "claude", "claude-opus-5-5", true, false, false, false, ""},
		{"codex subscription gpt on", "openai-codex", "gpt-5.4", true, true, true, true, "priority"},
		{"codex subscription gpt off", "openai-codex", "gpt-5.4", false, true, true, false, ""},
		{"unknown provider", "missing", "gpt-5.4", true, true, false, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveFastMode(agent, tc.provider, tc.model, tc.enabled)
			if got.Capability.IsGPT != tc.wantGPT || got.Capability.Supported != tc.wantSupp || got.Active != tc.wantActive || got.Wire != tc.wantWire {
				t.Fatalf("ResolveFastMode(%s, %s, %v) = %+v", tc.provider, tc.model, tc.enabled, got)
			}
		})
	}
}
