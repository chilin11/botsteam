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
