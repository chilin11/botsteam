package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestHandoffWindowAndReserve(t *testing.T) {
	for _, tc := range []struct{ window, prompt, want int }{
		{0, 99999, 16384}, {8192, 1, 0}, {16384, 0, 0}, {17000, 615, 1}, {65537, 1000, 48152}, {200000, 1000, 65536}, {70000, 53000, 0},
	} {
		if got := handoffBudget(tc.window, tc.prompt); got != tc.want {
			t.Errorf("%+v: got %d", tc, got)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"fixture":{"models":[{"id":"shared","contextWindow":24000}]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{opts: Options{AgentDir: dir}}
	for _, tc := range []struct {
		provider       string
		readback, want int
	}{{"fixture", 0, 24000}, {"fixture", 19000, 19000}, {"other", 0, 0}, {core.ACPProviderID, 0, 0}, {core.ACPProviderID, 18000, 18000}} {
		if got := e.handoffWindow(piruntime.EffectiveSettings{ProviderID: tc.provider, ModelID: "shared", ContextWindow: tc.readback}); got != tc.want {
			t.Errorf("%+v: got %d", tc, got)
		}
	}
}

func TestFitHandoffPriorityAndWireLimit(t *testing.T) {
	large := strings.Repeat("🌐中\n\"\\<&>", 1800)
	var turns []HandoffTurn
	for i := 0; i < 12; i++ {
		turns = append(turns, HandoffTurn{TaskID: fmt.Sprintf("t%02d", i), Status: core.TaskCompleted, Request: "goal-" + fmt.Sprint(i) + large, FinalReply: "start" + large + "choice-" + fmt.Sprint(i), ChangedFiles: []string{large, "go.mod"}, TestEvidence: large})
	}
	turns[6].Status = core.TaskInterrupted
	turns[6].Progress = "unfinished"
	turns[6].FinalReply = "unsafe"
	for _, budget := range []int{0, 1, 45, 128, 1024, 2048, 16384, 65536} {
		in := HandoffInput{Turns: turns, ContextWindow: 32768, PromptTokens: 16384 - budget, OriginalTaskID: "t00", OmittedTurns: 5}
		if budget == 65536 {
			in.ContextWindow = 150000
			in.PromptTokens = 1
		}
		out := FitHandoff(in)
		if len(out.Text) > budget*4 || !utf8.ValidString(out.Text) || strings.ContainsRune(out.Text, utf8.RuneError) || strings.Contains(out.Text, "unsafe") {
			t.Fatalf("bad output: budget %d, bytes %d", budget, len(out.Text))
		}
		if budget < 50 {
			if out.Text != "" || out.OmittedTurns != 17 {
				t.Fatal(out)
			}
			continue
		}
		var got []HandoffTurn
		if err := json.Unmarshal([]byte(strings.TrimPrefix(out.Text, handoffPrefix(out.OmittedTurns))), &got); err != nil {
			t.Fatalf("budget=%d: %v", budget, err)
		}
		if len(got)+out.OmittedTurns != 17 || len(got) == 0 || out.TruncatedTurns == 0 {
			t.Fatal(budget, len(got), out.OmittedTurns)
		}
		for j := 1; j < len(got); j++ {
			if got[j-1].TaskID >= got[j].TaskID {
				t.Fatal("not chronological")
			}
		}
		last := got[len(got)-1]
		if last.TaskID != "t11" || !strings.HasPrefix(last.FinalReply, "start") || !strings.HasSuffix(last.FinalReply, "choice-11") || !strings.Contains(last.FinalReply, "omitted") {
			t.Fatalf("latest answer lost: budget=%d", budget)
		}
		if budget >= 1024 && (got[0].TaskID != "t00" || !strings.Contains(out.Text, `"unconfirmed_progress":"unfinished"`)) {
			t.Fatalf("goal or WIP lost: budget=%d", budget)
		}
	}
}
