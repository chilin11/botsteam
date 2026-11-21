package piruntime

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
)

// Pi is the sole retry owner. Spread the later attempts of concurrent Runs
// across different caps so a busy provider does not get another synchronized burst.
// Disable inner provider retries so they cannot multiply the native attempt cap.
// Only the run-owned snapshot is changed; credentials and global settings stay put.
func snapshotTransientRetry(dir string) error {
	path := filepath.Join(dir, "settings.json")
	settings := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("read private Pi retry settings failed")
	}
	if err == nil && (json.Unmarshal(raw, &settings) != nil || settings == nil) {
		return errors.New("invalid private Pi retry settings")
	}
	retry := map[string]json.RawMessage{}
	if raw := settings["retry"]; len(raw) > 0 && (json.Unmarshal(raw, &retry) != nil || retry == nil) {
		return errors.New("invalid private Pi retry policy")
	}
	provider := map[string]json.RawMessage{}
	if raw := retry["provider"]; len(raw) > 0 && (json.Unmarshal(raw, &provider) != nil || provider == nil) {
		return errors.New("invalid private Pi provider retry policy")
	}
	capMs := 20_000 + rand.IntN(4_001) // Sample once per private Run, not per request.
	for key, value := range map[string]any{"enabled": true, "maxRetries": 10, "baseDelayMs": 2000, "maxAgentDelayMs": capMs} {
		retry[key], _ = json.Marshal(value)
	}
	provider["maxRetries"] = json.RawMessage("0")
	retry["provider"], _ = json.Marshal(provider)
	settings["retry"], _ = json.Marshal(retry)
	raw, err = json.Marshal(settings)
	if err != nil || len(raw) > maxConfigBytes {
		return errors.New("private Pi retry settings exceed limit")
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		return errors.New("write private Pi retry settings failed")
	}
	return nil
}
