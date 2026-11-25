package engine

import (
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/core"
)

func TestApplyFastModeEnv(t *testing.T) {
	agent := t.TempDir()
	models := `{
  "providers": {
    "cpa": {
      "api": "openai-responses",
      "baseUrl": "https://relay.invalid/v1",
      "apiKey": "k",
      "models": [{"id": "gpt-6.2-astra"}, {"id": "gemini-4-neon-xhigh"}]
    },
    "chat": {
      "api": "openai-completions",
      "baseUrl": "https://chat.invalid/v1",
      "apiKey": "k",
      "models": [{"id": "gpt-6.2-astra"}]
    },
    "claude": {
      "api": "anthropic-messages",
      "baseUrl": "https://claude.invalid",
      "apiKey": "k",
      "models": [{"id": "claude-opus-5-5"}]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}

	// Enabled on GPT Responses -> sets priority + frozen provider/model.
	env := map[string]string{}
	applyFastModeEnv(env, agent, &core.Employee{ProviderID: "cpa", ModelID: "gpt-6.2-astra", FastMode: true})
	if env["BOTSTEAM_FAST_MODE"] != "priority" || env["BOTSTEAM_FAST_MODE_PROVIDER"] != "cpa" || env["BOTSTEAM_FAST_MODE_MODEL"] != "gpt-6.2-astra" {
		t.Fatalf("unexpected fast env: %+v", env)
	}

	// Disabled on GPT Responses -> injects nothing.
	env = map[string]string{}
	applyFastModeEnv(env, agent, &core.Employee{ProviderID: "cpa", ModelID: "gpt-6.2-astra", FastMode: false})
	if len(env) != 0 {
		t.Fatalf("off must not set env: %+v", env)
	}

	// Stale/overridden non-GPT or non-Responses model -> inert, injects nothing.
	for _, emp := range []*core.Employee{
		{ProviderID: "cpa", ModelID: "gemini-4-neon-xhigh", FastMode: true},
		{ProviderID: "claude", ModelID: "claude-opus-5-5", FastMode: true},
		{ProviderID: "chat", ModelID: "gpt-6.2-astra", FastMode: true},
	} {
		env = map[string]string{}
		applyFastModeEnv(env, agent, emp)
		if len(env) != 0 {
			t.Fatalf("ineligible model %s/%s must stay inert, got %+v", emp.ProviderID, emp.ModelID, env)
		}
	}
}
