package piruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Pi is the sole retry owner: ten additional attempts at 2/4/8s, capped at 8s.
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
	for key, value := range map[string]any{"enabled": true, "maxRetries": 10, "baseDelayMs": 2000, "maxAgentDelayMs": 8000} {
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
