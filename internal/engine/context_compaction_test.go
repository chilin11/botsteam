package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

func compactionRows(t *testing.T, s *store.Store, taskID string) (starts, terminals []core.Event) {
	t.Helper()
	rows, err := s.ListEvents(context.Background(), taskID, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range rows {
		switch ev.Type {
		case "compaction_start":
			starts = append(starts, ev)
		case compactionSummaryEvent:
			terminals = append(terminals, ev)
		case "context_compacted", "compaction_end", "auto_compaction_end":
			t.Fatalf("raw compaction frame was persisted: %s", ev.Type)
		}
	}
	return starts, terminals
}

func decodeCompaction(t *testing.T, ev core.Event) compactionSummary {
	t.Helper()
	var out compactionSummary
	if err := json.Unmarshal([]byte(ev.Payload), &out); err != nil || out.Version != 1 || out.ID == "" {
		t.Fatalf("invalid projection: %+v %v", out, err)
	}
	return out
}

func TestCompactionProjectionManualRPCAndEvent(t *testing.T) {
	for _, mode := range []string{"dual-before", "dual-after"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("BOTSTEAM_CONTEXT_COMPACT_FRAMES", mode)
			ctx := context.Background()
			e, s, _ := contextFixture(t, nil)
			task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Context"})
			updates := make(chan core.Event, 32)
			e.SubscribeEvents(updates)
			defer e.UnsubscribeEvents(updates)
			notes := "password=private-retention-value\n" + strings.Repeat("\"\\\t", 1700)
			for i := 0; i < 2; i++ { // same body and kept-entry ID, distinct host attempts
				if _, err := e.CompactTask(ctx, task.ID, notes); err != nil {
					t.Fatal(err)
				}
			}
			starts, summaries := compactionRows(t, s, task.ID)
			if len(starts) != 2 || len(summaries) != 2 {
				t.Fatalf("starts=%d summaries=%d", len(starts), len(summaries))
			}
			for i, ev := range summaries {
				out := decodeCompaction(t, ev)
				if ev.TaskID != task.ID || ev.RunID != "" || ev.ID <= starts[i].ID || out.Trigger != "manual" || out.Engine != "pi" || out.State != "completed" || out.ErrorCode != nil || !out.Truncated {
					t.Fatalf("invalid terminal event %d: %+v", ev.ID, out.compactionIdentity)
				}
				if out.TokensBefore == nil || *out.TokensBefore != 8000 || out.EstimatedTokensAfter == nil || *out.EstimatedTokensAfter != 800 {
					t.Fatal("native token metadata was lost")
				}
				var start compactionIdentity
				if err := json.Unmarshal([]byte(starts[i].Payload), &start); err != nil || start.ID != out.ID || strings.Contains(starts[i].Payload, "summary_md") {
					t.Fatal("start is not an identity-only notice")
				}
				for _, needle := range []string{"private-", `"details"`, `"firstKeptEntryId"`} {
					if strings.Contains(ev.Payload, needle) {
						t.Fatal("private native data in persisted projection")
					}
				}
				for _, field := range []struct {
					value *string
					limit int
				}{{out.Summary, compactionSummaryLimit}, {out.RetentionNotes, compactionNotesLimit}} {
					escaped, _ := json.Marshal(field.value)
					if field.value == nil || !utf8.ValidString(*field.value) || len(escaped) > field.limit || !strings.Contains(*field.value, "[redacted]") {
						t.Fatal("field was not safely redacted and bounded")
					}
				}
			}
			if decodeCompaction(t, summaries[0]).ID == decodeCompaction(t, summaries[1]).ID {
				t.Fatal("distinct compactions used the same identity")
			}
			for _, want := range summaries {
				for {
					select {
					case got := <-updates:
						if got.Type != compactionSummaryEvent {
							continue
						}
						if got != want {
							t.Fatal("broadcast does not match persisted event")
						}
					case <-time.After(time.Second):
						t.Fatal("missing compaction broadcast")
					}
					break
				}
			}
		})
	}
}

func TestCompactionProjectionRPCFailureKeepsMeter(t *testing.T) {
	for _, mode := range []string{"failed", "aborted"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("BOTSTEAM_CONTEXT_COMPACT_FRAMES", mode)
			ctx := context.Background()
			e, s, _ := contextFixture(t, nil)
			task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Context"})
			before, err := s.LatestContextUsage(ctx, task.ID)
			if err != nil || len(before) == 0 {
				t.Fatal("missing baseline usage", err)
			}
			if res, err := e.CompactTask(ctx, task.ID, ""); res != nil || err == nil || strings.Contains(err.Error(), "private-native-error-marker") {
				t.Fatal("invalid compact failure")
			}
			starts, summaries := compactionRows(t, s, task.ID)
			if len(starts) != 1 || len(summaries) != 1 {
				t.Fatalf("starts=%d summaries=%d", len(starts), len(summaries))
			}
			out := decodeCompaction(t, summaries[0])
			if out.State != mode || out.ErrorCode == nil || *out.ErrorCode != "compaction_"+mode || out.Summary != nil || out.TokensBefore != nil || out.EstimatedTokensAfter != nil || strings.Contains(summaries[0].Payload, "private-native-error-marker") {
				t.Fatal("failure did not stay opaque and usage-free")
			}
			after, err := s.LatestContextUsage(ctx, task.ID)
			if err != nil || string(before) != string(after) {
				t.Fatal("failed compaction changed the meter", err)
			}
		})
	}
}

func TestCompactionProjectionThresholdAndIdle(t *testing.T) {
	for _, trigger := range []string{"threshold", "idle"} {
		t.Run(trigger, func(t *testing.T) {
			t.Setenv("BOTSTEAM_CONTEXT_TOKENS", "90000")
			ctx := context.Background()
			e, s, _ := contextFixture(t, nil)
			emp, err := s.GetEmployee(ctx, "bot_frontend")
			if err != nil || emp == nil {
				t.Fatal(err)
			}
			emp.AutoCompact = true
			if err := s.UpsertEmployee(ctx, emp); err != nil {
				t.Fatal(err)
			}
			task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "Context"})
			plan := e.planSession(ctx, task, emp)
			var runID string
			if trigger == "idle" {
				if _, err := e.SetIdleCompactionConfig(IdleCompactionConfig{Enabled: true, LeadSeconds: 120}); err != nil {
					t.Fatal(err)
				}
				lastUsed, ok := plan.lastUsed()
				if !ok {
					t.Fatal("missing session age")
				}
				now := lastUsed.Add(4 * time.Minute)
				if due, reason := e.IdleCompactionDue(ctx, task.ID, now); !due {
					t.Fatal(reason)
				}
				if count := e.SweepIdleCompactions(ctx, now); count != 1 {
					t.Fatalf("idle sweep compacted %d tasks", count)
				}
			} else {
				run, err := s.GetLatestRunByTask(ctx, task.ID)
				if err != nil || run == nil {
					t.Fatal(err)
				}
				runID = run.ID
				client, err := piruntime.NewClient(piruntime.Config{PiPath: e.opts.PiPath, WorkDir: t.TempDir(), SessionDir: plan.dir, SessionID: plan.id, SessionFile: plan.file})
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				if err := client.Start(ctx); err != nil {
					t.Fatal(err)
				}
				if compacted, err := e.projectCompactionBeforePrompt(ctx, client, task.ID, runID, emp, "", plan.marker, nil); err != nil || !compacted {
					t.Fatalf("compacted=%v err=%v", compacted, err)
				}
			}
			_, summaries := compactionRows(t, s, task.ID)
			if len(summaries) != 1 || summaries[0].RunID != runID {
				t.Fatal("compaction attributed to wrong run")
			}
			out := decodeCompaction(t, summaries[0])
			if out.Trigger != trigger || out.State != "completed" || out.RetentionNotes != nil {
				t.Fatalf("wrong terminal projection: %+v", out.compactionIdentity)
			}
		})
	}
}

func TestCompactionProjectionNativeAliasesAndOwnership(t *testing.T) {
	e, s := offlineEngine(t, nil)
	ctx := context.Background()
	root := &core.Task{ID: "compaction-test-root", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Channel: core.ChannelProject, Status: core.TaskPending, Title: "Root"}
	if err := s.CreateTask(ctx, root); err != nil {
		t.Fatal(err)
	}
	member := &core.Task{ID: "compaction-test-member", ParentID: root.ID, ProjectID: root.ProjectID, AssignedEmployeeID: "bot_backend_senior", Mode: core.ModeDirect, Channel: core.ChannelProject, Title: "Member"}
	if err := s.CreateTask(ctx, member); err != nil {
		t.Fatal(err)
	}
	receipts := e.newRunCompactionReceipts(member.ID, "member-run", nil)
	observe := func(kind, payload string, completed bool) {
		t.Helper()
		if got, err := receipts.observe(kind, []byte(payload)); err != nil || got != completed {
			t.Fatalf("%s: completed=%v err=%v", kind, got, err)
		}
	}
	observe("compaction_start", `{"reason":"overflow"}`, false)
	modern := `{"reason":"overflow","result":{"summary":"Token estimate","estimatedTokensAfter":0,"details":{"debug":"hidden"}}}`
	observe("compaction_end", modern, true)
	observe("auto_compaction_end", modern, false) // same observed start / host ID
	observe("auto_compaction_start", `{"reason":"threshold","compaction_id":"native-2"}`, false)
	legacy := `{"reason":"threshold","compactionId":"native-2","result":{"summary":"Token estimate"}}`
	observe("auto_compaction_end", legacy, true)
	observe("compaction_end", legacy, false)
	observe("compaction_end", `{"reason":"manual","result":{"summary":"RPC owns this"}}`, false)
	observe("compaction_start", `{"reason":"threshold"}`, false)
	observe("compaction_end", `{"errorMessage":"secret-runtime-error"}`, false)
	observe("auto_compaction_start", `{"reason":"threshold"}`, false)
	if err := receipts.settle(); err != nil {
		t.Fatal(err)
	}
	starts, summaries := compactionRows(t, s, member.ID)
	if len(starts) != 4 || len(summaries) != 4 {
		t.Fatalf("starts=%d summaries=%d", len(starts), len(summaries))
	}
	ids := map[string]bool{}
	for i, state := range []string{"completed", "completed", "failed", "aborted"} {
		ev := summaries[i]
		out := decodeCompaction(t, ev)
		if ids[out.ID] || ev.TaskID != member.ID || ev.RunID != "member-run" || out.State != state || out.TokensBefore != nil || strings.Contains(ev.Payload, "secret-runtime-error") || strings.Contains(ev.Payload, "hidden") {
			t.Fatalf("unexpected projection %d: %+v", i, out.compactionIdentity)
		}
		ids[out.ID] = true
		if i == 0 && (out.Trigger != "overflow" || out.EstimatedTokensAfter == nil || *out.EstimatedTokensAfter != 0) || i > 0 && out.EstimatedTokensAfter != nil {
			t.Fatal("confused zero and missing estimated metrics")
		}
	}
	if _, latest := compactionRows(t, s, root.ID); len(latest) != 0 {
		t.Fatal("member event was also reported on the root")
	}
}

func TestCompactionProjectionRequiresPersistenceBeforeBroadcast(t *testing.T) {
	e, s, _ := contextFixture(t, nil)
	task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Context"})
	emp := &core.Employee{ProviderID: core.ACPProviderID}
	a := newCompactionAttempt(task.ID, "", "manual", emp)
	if a.Engine != "antigravity" {
		t.Fatalf("ACP test fixture not recognized: %+v", emp)
	}
	updates := make(chan core.Event, 4)
	e.SubscribeEvents(updates)
	defer e.UnsubscribeEvents(updates)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	end := compactionTerminal{state: "completed", result: &compactionResult{Summary: "Native /compact receipt"}}
	if saved, err := a.finish(ctx, e, end, ""); saved || err == nil {
		t.Fatal("cancelled write should fail")
	}
	select {
	case <-updates:
		t.Fatal("published despite failing to persist")
	default:
	}
	if saved, err := a.finish(context.Background(), e, end, ""); !saved || err != nil {
		t.Fatal("failed SQLite attempt should not consume the ID", err)
	}
	got := <-updates
	_, rows := compactionRows(t, s, task.ID)
	out := decodeCompaction(t, got)
	if len(rows) != 1 || got != rows[0] || out.Summary != nil || out.TokensBefore != nil || out.EstimatedTokensAfter != nil {
		t.Fatal("committed event missing or contains invented ACP summary")
	}
}

func TestCompactionProjectionLegacyReadDoesNotRewrite(t *testing.T) {
	ctx := context.Background()
	e, s, trace := contextFixture(t, nil)
	task := contextTurn(t, e, s, SubmitTaskRequest{ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "Context"})
	before := len(contextTrace(t, trace))
	raw := `{"summary":"password=old-raw-secret", "tokensBefore":42000,"estimatedTokensAfter":0,"details":"other-raw-data"}`
	old, err := s.RecordEvent(ctx, task.ID, "prior-run", "context_compacted", raw)
	if err != nil {
		t.Fatal(err)
	}
	projected := ProjectCompactionEvent(*old)
	out := decodeCompaction(t, projected)
	if projected.ID != old.ID || projected.TaskID != old.TaskID || projected.RunID != old.RunID || projected.CreatedAt != old.CreatedAt || projected.Type != compactionSummaryEvent || out.Trigger != "threshold" || out.Summary == nil || *out.Summary != "password=[redacted]" || out.EstimatedTokensAfter != nil || strings.Contains(projected.Payload, "other-raw-data") {
		t.Fatal("unsafe or misattributed legacy projection")
	}
	if ProjectCompactionEvent(*old) != projected || ProjectCompactionEvent(projected) != projected {
		t.Fatal("legacy projection is not stable")
	}
	rows, err := s.ListEvents(ctx, task.ID, old.ID-1, 20)
	if err != nil || len(rows) != 1 || rows[0].Type != old.Type || rows[0].Payload != raw || len(contextTrace(t, trace)) != before {
		t.Fatal("legacy reads rewrote history or relaunched Pi")
	}
}
