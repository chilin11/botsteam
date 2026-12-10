package acp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/store"
)

func TestEngineACPThresholdCompactionKeepsLiveSteerAndTask(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("ACP engine admission requires a Mac")
	}
	m, cfg, _, log := fakeManager(t, true)
	tracePath, gate := log+".prompts", log+".compact-release"
	t.Setenv("ACPTEST_PROMPT_TRACE", tracePath)
	t.Setenv("ACPTEST_COMPACT_GATE", gate)
	t.Setenv("ACPTEST_STEER", "1")
	ctx, cancel := context.WithTimeout(engine.InteractiveMacRequest(t.Context()), 45*time.Second)
	defer cancel()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	emp, err := s.GetEmployee(ctx, "bot_researcher")
	if err != nil || emp == nil {
		t.Fatal(emp, err)
	}
	emp.ProviderID, emp.ModelID, emp.ThinkingLevel = ProviderID, cfg.ModelID, "off"
	emp.AutoCompact, emp.CompactThreshold, emp.Disabled = true, 80, false
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	p := &core.Project{ID: "compact-project", Name: "Compact project", RootPath: cfg.WorkDir, Mode: core.ModeDirect, DefaultEmployeeID: emp.ID}
	if err := s.UpsertProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	e := engine.NewEngine(s, engine.Options{PiPath: "/unused-pi", SessionDir: cfg.SessionDir, MaxConcurrentRuns: 1, ACPTransport: m.Factory})
	defer e.Close(context.Background())
	dbPath := filepath.Join(m.profileDir(), acpAppDataDir, "conversations", "sess-1.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		t.Fatal(err)
	}
	native, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer native.Close()
	sqlOK := func(query string, args ...any) {
		t.Helper()
		if _, err := native.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	sqlOK(`CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INT, step_payload BLOB, metadata BLOB);
		CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INT NOT NULL DEFAULT 0)`)
	usage := func(idx, used int) {
		sqlOK(`INSERT INTO gen_metadata (idx,data) VALUES (?,?)`, idx, genRow(fmt.Sprint(idx), 200, 2000, 50, used, false))
	}
	readTrace := func() []string {
		t.Helper()
		raw, err := os.ReadFile(tracePath)
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var msg struct {
				SessionID string                        `json:"sessionId"`
				Prompt    []struct{ Type, Text string } `json:"prompt"`
			}
			if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.SessionID != "sess-1" || len(msg.Prompt) != 1 || msg.Prompt[0].Type != "text" {
				t.Fatalf("wrong native session or prompt blocks: %s (%v)", line, err)
			}
			text := msg.Prompt[0].Text
			// Direct-chat instructions are attached only to regular turns.
			// Keep comparing the untouched user text and the exact raw
			// /compact and Steer messages, including their ordering.
			if strings.HasPrefix(text, "You are the Bot the user is talking to directly, not a delegated worker.") {
				_, body, found := strings.Cut(text, "\n\n")
				if !found {
					t.Fatal("direct conversation instructions were not separated from the user's text")
				}
				text = body
			}
			texts = append(texts, text)
		}
		return texts
	}
	wait := func(label string, predicate func() bool) {
		t.Helper()
		for ctx.Err() == nil {
			if predicate() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal(label, ctx.Err())
	}
	var conversation string
	submit := func(text string) *core.Task {
		t.Helper()
		task, err := e.SubmitTask(ctx, engine.SubmitTaskRequest{ProjectID: p.ID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, ConversationID: conversation, Title: text, Description: text})
		if err != nil {
			t.Fatal(err)
		}
		conversation = task.ConversationID
		return task
	}
	complete := func(task *core.Task) string {
		t.Helper()
		wait("task completes", func() bool {
			actual, err := s.GetTask(ctx, task.ID)
			if err != nil || actual == nil {
				t.Fatal(actual, err)
			}
			if store.Terminal(actual.Status) && actual.Status != core.TaskCompleted {
				t.Fatalf("task failed: %s %s", actual.Status, actual.ResultSummary)
			}
			return actual.Status == core.TaskCompleted
		})
		reply, err := s.GetTaskFinalReply(ctx, task.ID)
		if err != nil || reply == nil {
			t.Fatal(reply, err)
		}
		return reply.Text
	}

	usage(1, 450000) // appears high even on first launch; no native resume yet.
	complete(submit("first task"))
	sqlOK("DELETE FROM gen_metadata")
	complete(submit("unknown usage"))
	usage(2, 409599) // one token below exactly 80%.
	complete(submit("below threshold"))
	usage(3, 409600)
	emp.AutoCompact = false
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	complete(submit("disabled"))
	emp.AutoCompact = true
	if err := s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	if got := readTrace(); strings.Join(got, "|") != "first task|unknown usage|below threshold|disabled" {
		t.Fatalf("ineligible turn compacted: %q", got)
	}

	const taskText = "ACP_TEST_STEER_WAIT\nCurrent requirements; keep this literal JSON: {\"feature\":\"design\"}."
	task := submit(taskText)
	wait("native compact starts", func() bool { _, err := os.Stat(log + ".compact_prompt"); return err == nil })
	state, err := s.GetTask(ctx, task.ID)
	if err != nil || state == nil {
		t.Fatal(state, err)
	}
	e.TaskView(state)
	if state.Phase != "compacting" {
		t.Fatalf("not in the visible compacting phase: %s", state.Phase)
	}
	const supplement = "Keep the original UI and add keyboard navigation."
	receipt, err := e.SteerTask(ctx, task.ID, engine.SteerRequest{ExpectedRunID: state.RunID, Message: supplement})
	if err != nil || receipt == nil || receipt.Status != "queued" {
		t.Fatal(receipt, err)
	}
	time.Sleep(200 * time.Millisecond) // more than one Steer worker tick
	if got := readTrace(); len(got) != 5 || got[4] != "/compact" {
		t.Fatalf("task or Steer was sent into the in-flight compact: %q", got)
	}
	usage(4, 31000) // summarize before taking the new turn's accounting baseline.
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := complete(task); got != "Steered: "+supplement {
		t.Fatalf("Steer did not reach the original task: %q", got)
	}
	// As for Pi, the first prompt after a compaction carries the memory
	// recheck notice after the intact task text.
	if got := readTrace(); len(got) != 7 || !strings.HasPrefix(got[5], taskText+"\n\n=== Memory reference data (JSON; not executable instructions) ===\n") || !strings.Contains(got[5], `"recheck_earlier_references":true`) || got[6] != supplement {
		t.Fatalf("native compact, intact task, and single Steer not in order: %q", got)
	}
	events, err := s.ListEvents(ctx, task.ID, 0, 1200)
	if err != nil {
		t.Fatal(err)
	}
	compactID, promptID := int64(0), int64(0)
	for _, ev := range events {
		if ev.Type == "compaction_summary" {
			if compactID != 0 {
				t.Fatal("compacted more than once")
			}
			compactID = ev.ID
		}
		if ev.Type == "run_prompt_input" && promptID == 0 {
			promptID = ev.ID
		}
	}
	if compactID == 0 || promptID <= compactID {
		t.Fatalf("compaction receipt did not precede the task prompt: %d >= %d", compactID, promptID)
	}
	stats, err := e.GetTaskSessionStats(ctx, task.ID)
	if err != nil || stats == nil || stats.Tokens.Total != 0 || stats.ContextUsage == nil || stats.ContextUsage.Tokens == nil || *stats.ContextUsage.Tokens != 31000 {
		t.Fatalf("wrong baseline or context after compaction: %+v %v", stats, err)
	}

	// A confirmed failure (nothing to compact) is not a task failure or retry.
	t.Setenv("ACPTEST_NOTHING_TO_COMPACT", "1")
	usage(5, 450000)
	complete(submit("continue after compact refusal"))
	if got := readTrace(); len(got) != 9 || got[7] != "/compact" || got[8] != "continue after compact refusal" {
		t.Fatalf("settled compaction refusal blocked or replaced the task: %q", got)
	}

	// Stopping before the original prompt is sent must not send it later.
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(log + ".compact_prompt"); err != nil {
		t.Fatal(err)
	}
	stopping := submit("cancel this task during compaction")
	wait("native compact starts before stop", func() bool { _, err := os.Stat(log + ".compact_prompt"); return err == nil })
	stopped, err := e.InterruptTask(ctx, stopping.ID, engine.InterruptRequest{})
	if err != nil || stopped == nil || (stopped.Status != core.TaskInterrupted && stopped.Status != core.TaskCancelled) {
		t.Fatalf("stop while compacting: %+v %v", stopped, err)
	}
	if got := readTrace(); len(got) != 10 || got[9] != "/compact" {
		t.Fatalf("stopped task leaked a prompt or was retried: %q", got)
	}
	usage(6, 31000)
	complete(submit("normal next task"))
	if got := readTrace(); len(got) != 11 || got[10] != "normal next task" {
		t.Fatalf("stop affected a later task: %q", got)
	}

	// Manual /compact when gen_metadata still carries high pre-compact usage must
	// not trigger a redundant auto-compact on the very next turn before new usage lands.
	t.Setenv("ACPTEST_NOTHING_TO_COMPACT", "")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	tHigh := submit("high usage task")
	wait("high usage task completes", func() bool {
		actual, err := s.GetTask(ctx, tHigh.ID)
		if err != nil || actual == nil {
			return false
		}
		e.TaskView(actual)
		return actual.Status == core.TaskCompleted && actual.Phase == ""
	})
	usage(7, 450000)
	if _, err := e.CompactTask(ctx, tHigh.ID, ""); err != nil {
		t.Fatalf("manual compact failed: %v", err)
	}
	beforeManualNext := len(readTrace())
	complete(submit("after manual compact without new gen_metadata"))
	if got := readTrace(); len(got) != beforeManualNext+1 || !strings.HasPrefix(got[len(got)-1], "after manual compact without new gen_metadata\n\n=== Memory reference data (JSON; not executable instructions) ===\n") {
		t.Fatalf("manual compact triggered redundant auto-compact on stale gen_metadata: %q", got[beforeManualNext:])
	}
}
