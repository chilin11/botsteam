package piruntime

import (
	"encoding/json"
	"testing"
)

func TestSessionStatsDoesNotTreatMissingCountsAsZero(t *testing.T) {
	for _, raw := range []string{`{}`, `{"tokens":null}`, `{"tokens":{"total":100}}`, `{"tokens":{"input":null,"output":1,"cacheRead":0,"cacheWrite":0}}`, `{"tokens":{"input":-1,"output":1,"cacheRead":0,"cacheWrite":0}}`, `{"tokens":{"input":1.5,"output":1,"cacheRead":0,"cacheWrite":0}}`} {
		if _, err := decodeSessionStats(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted unknown counts: %s", raw)
		}
	}
	stats, err := decodeSessionStats(json.RawMessage(`{"tokens":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}`))
	if err != nil || stats.ContextUsage != nil || stats.Tokens != (TokenCounts{}) {
		t.Fatalf("explicit zero usage with unknown occupancy: %+v %v", stats, err)
	}
}
