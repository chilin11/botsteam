package sshmcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

type fixtureConflict struct{}

func (fixtureConflict) Error() string                { return "SQL private body" }
func (fixtureConflict) MemoryConflictReason() string { return "revision_mismatch" }
func TestMemoryConflictProjection(t *testing.T) {
	for _, member := range []bool{false, true} {
		c := coordinatorCatalog{member: member}
		raw := c.invoke(t.Context(), json.RawMessage(`1`), "memory_forget", json.RawMessage(`{"id":"mem_x","revision":1}`), func(context.Context, string, json.RawMessage) (any, error) { return nil, fixtureConflict{} })
		if !strings.Contains(string(raw), "revision_mismatch") || !strings.Contains(string(raw), "conflict") || strings.Contains(string(raw), "private") {
			t.Fatalf("unsafe or missing conflict %s", raw)
		}
	}
}

type memoryFailure string

func (f memoryFailure) Error() string                { return "private SQL path" }
func (f memoryFailure) MemoryConflictReason() string { return string(f) }
func (f memoryFailure) MemoryInputReason() string    { return string(f) }

func TestMemoryErrorAllowlistAndSchema(t *testing.T) {
	for _, member := range []bool{false, true} {
		c := coordinatorCatalog{member: member}
		for _, reason := range []string{"employee_core_limit", "summary_invalid", "summary_too_long", "summary_sync_required", "invalid_pin_tier", "invalid_pin_transition", "possible_credential", "revision_pair_required", "private-input"} {
			raw := c.invoke(t.Context(), json.RawMessage(`1`), "memory_save", json.RawMessage(`{"title":"a","content":"b","pin_tier":""}`), func(context.Context, string, json.RawMessage) (any, error) { return nil, memoryFailure(reason) })
			msg := payload(t, raw, true)
			if strings.Contains(msg, "private") {
				t.Fatal(msg)
			}
			if reason == "private-input" {
				continue
			}
			code := "invalid_input"
			if reason == "employee_core_limit" {
				code = "conflict"
			}
			var result struct{ Code, Reason string }
			if json.Unmarshal([]byte(msg), &result) != nil || result.Reason != reason || result.Code != code {
				t.Fatal(msg)
			}
		}
		for key, reason := range map[string]string{`"pin_tier":"private-tier"`: "invalid_pin_tier", `"summary":"` + strings.Repeat("字", 121) + `"`: "summary_too_long"} {
			raw := c.invoke(t.Context(), json.RawMessage(`1`), "memory_save", json.RawMessage(`{"title":"a","content":"b",`+key+`}`), func(context.Context, string, json.RawMessage) (any, error) {
				t.Fatal("invalid schema reached host")
				return nil, nil
			})
			if msg := payload(t, raw, true); !strings.Contains(msg, reason) || strings.Contains(msg, "private") {
				t.Fatal(msg)
			}
		}
	}
}
