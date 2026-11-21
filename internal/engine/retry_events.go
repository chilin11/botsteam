package engine

import (
	"encoding/json"

	"botsteam/internal/piruntime"
)

// retryEventPayload discards raw upstream text, URLs and credentials. Only
// actual Pi events produce UI progress, never inferred or invented attempts.
func retryEventPayload(kind string, raw []byte) (string, bool) {
	switch kind {
	case "auto_retry_start":
		var event struct {
			Attempt int    `json:"attempt"`
			Max     int    `json:"maxAttempts"`
			Delay   int    `json:"delayMs"`
			Error   string `json:"errorMessage"`
		}
		if json.Unmarshal(raw, &event) != nil || event.Max < 1 || event.Max > 100 || event.Attempt < 1 || event.Attempt > event.Max || event.Delay < 0 || event.Delay > 3600000 {
			return "", false
		}
		category, status, detail := piruntime.RetryObservation(event.Error)
		progress := map[string]any{"attempt": event.Attempt, "max_attempts": event.Max, "delay_ms": event.Delay, "category": category}
		if status != 0 {
			progress["status"] = status
		}
		if detail != "" {
			progress["detail"] = detail
		}
		out, _ := json.Marshal(progress)
		return string(out), true
	case "auto_retry_end":
		var event struct {
			Success *bool `json:"success"`
			Attempt int   `json:"attempt"`
		}
		if json.Unmarshal(raw, &event) != nil || event.Success == nil || event.Attempt < 0 || event.Attempt > 100 {
			return "", false
		}
		out, _ := json.Marshal(map[string]any{"success": *event.Success, "attempt": event.Attempt})
		return string(out), true
	}
	return "", false
}
