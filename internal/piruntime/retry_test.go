package piruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestTransientRetrySnapshotIsBoundedAndPrivate(t *testing.T) {
	source := t.TempDir()
	path := filepath.Join(source, "settings.json")
	original := `{"unknown":{"keep":true},"compaction":{"enabled":false,"reserveTokens":1234},"retry":{"enabled":false,"maxRetries":999,"baseDelayMs":1,"provider":{"maxRetries":999,"timeoutMs":4321},"keep":true}}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(Config{AgentDir: source, TransientRetry: true})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	raw, err := os.ReadFile(filepath.Join(client.cfg.AgentDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]any
	if err = json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	retry := settings["retry"].(map[string]any)
	if cap, ok := retry["maxAgentDelayMs"].(float64); !ok || cap < 20_000 || cap > 24_000 {
		t.Fatalf("unexpected per-run retry cap: %v", retry["maxAgentDelayMs"])
	}
	for key, want := range map[string]any{"enabled": true, "maxRetries": float64(10), "baseDelayMs": float64(2000), "keep": true} {
		if retry[key] != want {
			t.Fatalf("retry.%s=%v; want %v", key, retry[key], want)
		}
	}
	provider := retry["provider"].(map[string]any)
	if provider["maxRetries"] != float64(0) || provider["timeoutMs"] != float64(4321) || settings["unknown"].(map[string]any)["keep"] != true || settings["compaction"].(map[string]any)["reserveTokens"] != float64(1234) {
		t.Fatalf("snapshot changed unrelated settings: %s", raw)
	}
	info, err := os.Stat(filepath.Join(client.cfg.AgentDir, "settings.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("retry snapshot is not private")
	}
	if raw, err = os.ReadFile(path); err != nil || string(raw) != original {
		t.Fatal("source settings were changed")
	}
	unchanged, err := NewClient(Config{AgentDir: source})
	if err != nil {
		t.Fatal(err)
	}
	defer unchanged.Close()
	// Only the always-on cacheWarming pin may differ; retry stays the template's.
	var want, got map[string]json.RawMessage
	_ = json.Unmarshal([]byte(original), &want)
	want["cacheWarming"] = json.RawMessage(`"off"`)
	wantRaw, _ := json.Marshal(want)
	if raw, err = os.ReadFile(filepath.Join(unchanged.cfg.AgentDir, "settings.json")); err != nil || json.Unmarshal(raw, &got) != nil || string(got["retry"]) != string(want["retry"]) || string(raw) != string(wantRaw) {
		t.Fatalf("retry settings changed without an explicit run policy: %s", raw)
	}
}

func TestTransientRetrySnapshotRejectsInvalidPolicy(t *testing.T) {
	for _, raw := range []string{`null`, `{"retry":null}`, `{"retry":{"provider":[]}}`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		client, err := NewClient(Config{AgentDir: dir, TransientRetry: true})
		if client != nil {
			client.Close()
		}
		if err == nil {
			t.Fatalf("invalid retry policy accepted: %s", raw)
		}
	}
}
