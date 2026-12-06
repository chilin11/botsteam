package acp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	"botsteam/internal/piruntime"
)

func TestBridgeAnswersNativeQuestionsThroughEngine(t *testing.T) {
	_, cfg, _, log := fakeManager(t, true)
	var mu sync.Mutex
	var asked []piruntime.ACPQuestion
	var callIDs []string
	cfg.ACPAsk = func(ctx context.Context, callID string, q piruntime.ACPQuestion) (piruntime.ACPAnswer, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, q)
		callIDs = append(callIDs, callID)
		switch len(asked) {
		case 1:
			return piruntime.ACPAnswer{Choice: 1}, nil // production
		case 2:
			return piruntime.ACPAnswer{Choice: -1, Text: "after the demo"}, nil
		default:
			return piruntime.ACPAnswer{Choice: 1}, nil // Beta
		}
	}
	text, err, _ := runTurn(t, cfg, "ACP_TEST_ASK")
	if err != nil {
		t.Fatal(err)
	}
	init, _ := os.ReadFile(log + ".session_new")
	if !strings.Contains(string(init), `"elicitation":{"form":{}}`) {
		t.Fatalf("elicitation not advertised: %s", init)
	}
	parts := strings.Split(strings.TrimPrefix(text, "Asked: "), " | ")
	if len(parts) != 3 {
		t.Fatalf("answers = %q", text)
	}
	var form struct {
		Action  string            `json:"action"`
		Content map[string]string `json:"content"`
	}
	if json.Unmarshal([]byte(parts[0]), &form) != nil || form.Action != "accept" || form.Content["q1"] != "2" || form.Content["q2_other"] != "after the demo" || len(form.Content) != 2 {
		t.Fatalf("form answer = %s", parts[0])
	}
	if !strings.Contains(parts[1], `"outcome":"selected"`) || !strings.Contains(parts[1], `"optionId":"opt-b"`) {
		t.Fatalf("interaction answer = %s", parts[1])
	}
	if !strings.Contains(parts[2], `"action":"decline"`) {
		t.Fatalf("multi-select must be declined: %s", parts[2])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 3 || asked[0].Question != "Which deploy target?" || asked[0].Options[1].Label != "production" || asked[1].Question != "Ship it?" || asked[2].Question != "Pick a flavor" || asked[2].Options[0].Label != "Alpha" {
		t.Fatalf("questions = %+v", asked)
	}
	if callIDs[0] == callIDs[1] || callIDs[1] == callIDs[2] {
		t.Fatalf("call IDs must be unique: %v", callIDs)
	}
}

func TestBridgeWithoutQuestionRouteNeverAutoAnswers(t *testing.T) {
	_, cfg, _, log := fakeManager(t, true)
	text, err, _ := runTurn(t, cfg, "ACP_TEST_ASK")
	if err != nil {
		t.Fatal(err)
	}
	init, _ := os.ReadFile(log + ".session_new")
	if strings.Contains(string(init), "elicitation") {
		t.Fatalf("elicitation advertised without a question route: %s", init)
	}
	parts := strings.Split(strings.TrimPrefix(text, "Asked: "), " | ")
	if len(parts) != 3 || !strings.Contains(parts[0], `"action":"cancel"`) || !strings.Contains(parts[1], `"outcome":"cancelled"`) || strings.Contains(parts[1], "opt-") {
		t.Fatalf("answers = %q", text)
	}
}

func TestParseAskQuestionShapes(t *testing.T) {
	ok := func(schema string) []nativeQuestion {
		t.Helper()
		qs, good := parseAskQuestion("form", json.RawMessage(schema))
		if !good {
			t.Fatalf("rejected %s", schema)
		}
		return qs
	}
	qs := ok(`{"properties":{"q10":{"type":"string","title":"Later","enum":["a","b"]},"q2":{"type":"string","title":"Second","oneOf":[{"const":"1","title":"x"},{"const":"2","title":"y"}]}}}`)
	if len(qs) != 2 || qs[0].key != "q2" || qs[1].key != "q10" || qs[0].other || qs[1].values[1] != "b" {
		t.Fatalf("parsed = %+v", qs)
	}
	for _, bad := range []string{
		`{"properties":{}}`,
		`{"properties":{"name":{"type":"string","title":"Name"}}}`,                                                     // not ask_question
		`{"properties":{"q1":{"type":"string","title":"Free text"}}}`,                                                  // no choices
		`{"properties":{"q1":{"type":"string","title":"One","enum":["only"]}}}`,                                        // < 2 options
		`{"properties":{"q1":{"type":"string","title":"Dup","enum":["A","a"]}}}`,                                       // duplicate labels
		`{"properties":{"q1":{"type":"boolean","title":"Yes?"}}}`,                                                      // not a choice
		`{"properties":{"q1_other":{"type":"string","title":"Other"}}}`,                                                // orphan other
		`{"properties":{"q1":{"type":"string","title":"","enum":["a","b"]}}}`,                                          // no question
		`{"properties":{"q1":{"type":"string","title":"T","oneOf":[{"title":"no const"},{"const":"2","title":"y"}]}}}`, // missing const
	} {
		if _, good := parseAskQuestion("form", json.RawMessage(bad)); good {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, good := parseAskQuestion("url", json.RawMessage(`{"properties":{"q1":{"type":"string","title":"T","enum":["a","b"]}}}`)); good {
		t.Fatal("accepted a URL elicitation")
	}
}
