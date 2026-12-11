package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func questionFixture(t *testing.T) (*Engine, *core.Task, *job) {
	t.Helper()
	e, _, task, j := planFixture(t)
	e.mu.Lock()
	j.runID, j.phase = "run_question", "running"
	e.mu.Unlock()
	t.Cleanup(func() { e.cancelRunQuestions(task.ID, "run_question"); e.cancelRunQuestions(task.ID, "run_next") })
	return e, task, j
}
func questionInput() QuestionInput {
	return QuestionInput{Question: "是否清理共享缓存？", Options: []QuestionOption{{Label: "暂不清理", Description: "保留现有缓存"}, {Label: "按说明清理", Description: "仅限已说明的共享构建缓存"}}}
}
func TestQuestionAnswerKeepsRunAndIsExactlyOnce(t *testing.T) {
	e, task, j := questionFixture(t)
	ctx := context.Background()
	q, err := e.CreateQuestion(ctx, task.ID, j.runID, "call-question", questionInput())
	if err != nil {
		t.Fatal(err)
	}
	if j.phase != "waiting_input" || q.TaskID != task.ID || q.EmployeeID != task.AssignedEmployeeID || q.RunID != j.runID {
		t.Fatal("question lost owner or waiting phase", q)
	}
	if refs, err := e.PendingQuestionReferences(); err != nil || len(refs) != 1 || refs[0] != (QuestionReference{ID: q.ID, TaskID: q.TaskID, RunID: q.RunID}) || len(e.PendingQuestions("")) != 0 {
		t.Fatalf("global references mixed with exact project enumeration: %+v err=%v", refs, err)
	}
	q.Options[0].Label = "tampered"
	same, err := e.CreateQuestion(ctx, task.ID, j.runID, "call-question", questionInput())
	if err != nil || same.ID != q.ID || same.Options[0].Label != "暂不清理" {
		t.Fatal("create replay or ownership isolation failed", same, err)
	}
	index := 0
	answer := QuestionAnswer{ChoiceIndex: &index}
	resolved, err := e.ResolveQuestion(ctx, q.ID, task.ID, j.runID, answer)
	if err != nil || resolved.Answer.Label != "暂不清理" || j.phase != "running" {
		t.Fatal("answer did not resume the same Run", resolved, err)
	}
	resolved.Answer.Label = "client mutation"
	if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, j.runID, answer); err != nil {
		t.Fatal("same answer replay should be idempotent", err)
	}
	other := 1
	if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, j.runID, QuestionAnswer{ChoiceIndex: &other}); err == nil {
		t.Fatal("conflicting second answer accepted")
	}
	polled, err := e.PollQuestion(ctx, task.ID, j.runID, "call-question", q.ID)
	if err != nil || polled.Status != "answered" || polled.Answer.Label != "暂不清理" {
		t.Fatal("tool did not receive the actual answer", polled, err)
	}
	if len(e.PendingQuestions(task.ProjectID)) != 0 {
		t.Fatal("answered question stayed pending")
	}
	if refs, err := e.PendingQuestionReferences(); err != nil || len(refs) != 0 {
		t.Fatalf("resolved question stayed in global snapshot: %+v err=%v", refs, err)
	}
	events, _ := e.store.ListEventsForProject(ctx, task.ProjectID, 0, 100)
	answers := 0
	for _, event := range events {
		if event.Type == "question_answered" {
			answers++
		}
	}
	if answers != 1 {
		t.Fatal("answer was emitted more than once", answers)
	}
}
func TestQuestionPollingDisconnectDoesNotCancelHumanDecision(t *testing.T) {
	e, task, j := questionFixture(t)
	q, err := e.CreateQuestion(context.Background(), task.ID, j.runID, "call", questionInput())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := e.PollQuestion(ctx, task.ID, j.runID, "call", q.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if len(e.PendingQuestions(task.ProjectID)) != 1 {
		t.Fatal("a transport timeout discarded the user's decision")
	}
	if _, err := e.PollQuestion(context.Background(), task.ID, j.runID, "wrong-call", q.ID); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("another call could read the answer", err)
	}
	resolved, err := e.ResolveQuestion(context.Background(), q.ID, task.ID, j.runID, QuestionAnswer{Cancelled: true})
	if err != nil || !resolved.Answer.Cancelled || resolved.Answer.Label != "" {
		t.Fatal("cancellation was interpreted as consent", resolved, err)
	}
	if _, err := e.PollQuestion(context.Background(), task.ID, j.runID, "call", q.ID); err != nil {
		t.Fatal(err)
	}
}
func TestQuestionsRejectOldRunsStopsAndInvalidChoices(t *testing.T) {
	e, task, j := questionFixture(t)
	ctx := context.Background()
	q, err := e.CreateQuestion(ctx, task.ID, j.runID, "call", questionInput())
	if err != nil {
		t.Fatal(err)
	}
	badIndex := 4
	for _, answer := range []QuestionAnswer{{}, {ChoiceIndex: &badIndex}, {Cancelled: true, Text: "yes"}, {Label: "forged", Text: "yes"}, {Text: strings.Repeat("x", 2001)}} {
		if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, j.runID, answer); err == nil {
			t.Fatal("invalid answer accepted", answer)
		}
	}
	e.mu.Lock()
	j.runID, j.phase = "run_next", "running"
	e.mu.Unlock()
	if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, "run_question", QuestionAnswer{Cancelled: true}); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("old Run continued", err)
	}
	if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, "run_next", QuestionAnswer{Cancelled: true}); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("old card answered the new Run", err)
	}
	if len(e.PendingQuestions(task.ProjectID)) != 0 {
		t.Fatal("old Run question leaked into current inbox")
	}
	e.cancelRunQuestions(task.ID, "run_question")
	q, err = e.CreateQuestion(ctx, task.ID, "run_next", "call", questionInput())
	if err != nil {
		t.Fatal(err)
	}
	j.cancel()
	if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, "run_next", QuestionAnswer{Text: "do it"}); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("user stop was bypassed", err)
	}
}
func TestQuestionValidationAndCustomAnswer(t *testing.T) {
	e, task, j := questionFixture(t)
	ctx := context.Background()
	for _, input := range []QuestionInput{{Question: "one option", Options: []QuestionOption{{Label: "one"}}}, {Question: "duplicates", Options: []QuestionOption{{Label: " Yes "}, {Label: "yes"}}}, {Question: strings.Repeat("x", 1201), Options: questionInput().Options}} {
		if _, err := e.CreateQuestion(ctx, task.ID, j.runID, "invalid", input); err == nil {
			t.Fatal("invalid question accepted")
		}
	}
	q, err := e.CreateQuestion(ctx, task.ID, j.runID, "custom", questionInput())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.CreateQuestion(ctx, task.ID, j.runID, "second", questionInput()); err == nil {
		t.Fatal("two concurrent decisions in one Run accepted")
	}
	if len(e.PendingQuestions("other-project")) != 0 {
		t.Fatal("question crossed project scope")
	}
	q, err = e.ResolveQuestion(ctx, q.ID, task.ID, j.runID, QuestionAnswer{Text: "  先列出候选，不清理  "})
	if err != nil || q.Answer.Text != "先列出候选，不清理" || q.Answer.ChoiceIndex != nil || q.Answer.Cancelled {
		t.Fatal("custom answer corrupted", q, err)
	}
}

func TestQuestionTeardownClosesWaitAndRejectsLateCreate(t *testing.T) {
	e, task, j := questionFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	q, err := e.CreateQuestion(ctx, task.ID, j.runID, "call", questionInput())
	if err != nil {
		t.Fatal(err)
	}
	wait := make(chan error, 1)
	go func() { _, err := e.PollQuestion(ctx, task.ID, q.RunID, "call", q.ID); wait <- err }()
	e.cancelRunQuestions(task.ID, q.RunID)
	if err := <-wait; !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("teardown did not wake the waiting tool", err)
	}
	if _, err := e.CreateQuestion(ctx, task.ID, q.RunID, "late", questionInput()); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("teardown allowed a new question", err)
	}
	if _, err := e.ResolveQuestion(ctx, q.ID, task.ID, q.RunID, QuestionAnswer{Cancelled: true}); !errors.Is(err, ErrQuestionInactive) {
		t.Fatal("teardown accepted an answer", err)
	}
	if len(e.PendingQuestions(task.ProjectID)) != 0 {
		t.Fatal("teardown left an active question")
	}
}

func TestACPQuestionUsesSameFlowAndStopRetiresIt(t *testing.T) {
	e, task, j := questionFixture(t)
	waitPending := func() UserQuestion {
		t.Helper()
		for i := 0; i < 200; i++ {
			if qs := e.PendingQuestions(task.ProjectID); len(qs) == 1 {
				return qs[0]
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("native question never became pending")
		return UserQuestion{}
	}
	q := piruntime.ACPQuestion{Question: "Deploy where?", Options: []piruntime.ACPQuestionOption{{Label: "staging"}, {Label: "production"}}}
	type result struct {
		a   piruntime.ACPAnswer
		err error
	}
	done := make(chan result, 1)
	go func() {
		a, err := e.askACP(context.Background(), task.ID, j.runID, "agy-question-1", q)
		done <- result{a, err}
	}()
	pending := waitPending()
	if pending.Question != "Deploy where?" || pending.Options[1].Label != "production" {
		t.Fatal("native question lost its shape", pending)
	}
	one := 1
	if _, err := e.ResolveQuestion(context.Background(), pending.ID, task.ID, j.runID, QuestionAnswer{ChoiceIndex: &one}); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || r.a.Choice != 1 || r.a.Cancelled {
		t.Fatal("choice not returned", r)
	}
	go func() {
		a, err := e.askACP(context.Background(), task.ID, j.runID, "agy-question-2", q)
		done <- result{a, err}
	}()
	pending = waitPending()
	if _, err := e.ResolveQuestion(context.Background(), pending.ID, task.ID, j.runID, QuestionAnswer{Text: "canary first"}); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || r.a.Choice != -1 || r.a.Text != "canary first" {
		t.Fatal("custom answer not returned", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		a, err := e.askACP(ctx, task.ID, j.runID, "agy-question-3", q)
		done <- result{a, err}
	}()
	waitPending()
	cancel()
	if r := <-done; !r.a.Cancelled || !errors.Is(r.err, context.Canceled) {
		t.Fatal("a stopped turn must cancel, not answer", r)
	}
	if len(e.PendingQuestions(task.ProjectID)) != 0 || j.phase != "running" {
		t.Fatal("stopped native question stayed pending", j.phase)
	}
}
