package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func eightNodeDispatch() DelegationPlan {
	p := DelegationPlan{ID: "eight", Summary: "Four independent pairs"}
	for i := 0; i < 8; i++ {
		key := fmt.Sprintf("step%d", i)
		w := PlannedWork{Key: key, EmployeeID: "bot_frontend", Title: key, Description: "Inspect " + key, Acceptance: "Report findings", ReadOnly: true}
		if i >= 4 {
			w.DependsOn = []string{p.Tasks[i-4].Key}
		}
		p.Tasks = append(p.Tasks, w)
	}
	return p
}

func TestDispatchEightNodeConcurrentReplay(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{}, 2)
	resume := make(chan struct{})
	e.opts.ACPLocalAdmission = func() error {
		select {
		case entered <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-resume:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	type result struct {
		receipt *PlanReceipt
		err     error
	}
	done := make(chan result, 2)
	plan := eightNodeDispatch()
	plan.Tasks[0].Assessment = &WorkAssessment{Class: "routine", Reason: "inspect", Escalates: ":none"}
	for i := 0; i < 2; i++ {
		go func() { r, err := e.DelegatePlan(ctx, parent.ID, plan); done <- result{r, err} }()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("routing serialized under the engine lock")
		}
	}
	beforeCommit := time.Now()
	close(resume)
	a, b := <-done, <-done
	if a.err != nil || b.err != nil {
		t.Fatal(a.err, b.err)
	}
	rows, err := s.ChildStates(ctx, parent.ID)
	if err != nil || len(rows) != 8 {
		t.Fatal(len(rows), err)
	}
	plans, err := s.TaskPlans(ctx, parent.ID)
	if err != nil || len(plans) != 1 {
		t.Fatal(len(plans), err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, n := range a.receipt.Tasks {
		j := e.jobs[n.TaskID]
		if n.TaskID != b.receipt.Tasks[i].TaskID || j == nil || j.submittedAt.After(beforeCommit) || j.submittedAt.IsZero() {
			t.Fatal("replayed node or lost submission time", i)
		}
	}
}

func TestDispatchEightNodeRejectsStalePreflight(t *testing.T) {
	for _, change := range []string{"stop", "run", "member", "permission", "pause", "retry"} {
		t.Run(change, func(t *testing.T) {
			e, s, parent, j := planFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			expectedChildren := 0
			if change == "retry" {
				source := &core.Task{ID: "source", ParentID: parent.ID, ProjectID: parent.ProjectID, AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "earlier"}
				if err := s.CreateTask(ctx, source); err != nil {
					t.Fatal(err)
				}
				if err := s.FinalizeTask(ctx, source.ID, "", core.TaskCompleted, core.RunSettled, "done", "", nil); err != nil {
					t.Fatal(err)
				}
				e.setPhase(j, "waiting_children")
			}
			if change == "permission" {
				project, err := s.GetProject(ctx, parent.ProjectID)
				if err != nil {
					t.Fatal(err)
				}
				policy, err := s.ProjectPolicy(ctx, parent.ProjectID)
				if err != nil {
					t.Fatal(err)
				}
				policy.Root = project.RootPath
				policy.Explicit = true
				policy.Capabilities = []string{"files"}
				if err = s.PutProjectPolicy(ctx, policy); err != nil {
					t.Fatal(err)
				}
			}
			entered, resume := make(chan struct{}), make(chan struct{})
			e.opts.ACPLocalAdmission = func() error {
				close(entered)
				select {
				case <-resume:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			done := make(chan error, 1)
			go func() { _, err := e.DelegatePlan(ctx, parent.ID, eightNodeDispatch()); done <- err }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			want := store.ErrPlanStale
			switch change {
			case "stop":
				if _, _, err := e.beginStop(ctx, parent.ProjectID, ""); err != nil {
					t.Fatal(err)
				}
				defer e.endStop(parent.ProjectID)
				want = ErrProjectStopping
			case "run":
				e.mu.Lock()
				j.runID = "next"
				e.mu.Unlock()
			case "retry":
				retry, err := e.RetryTask(ctx, "source", RetryRequest{})
				if err != nil || retry.ParentID != parent.ID {
					t.Fatal(retry, err)
				}
				expectedChildren = 2
			case "pause":
				if _, err := s.InterruptControl(ctx, parent.ID, "", "user stop"); err != nil {
					t.Fatal(err)
				}
			case "member":
				emp, err := s.GetEmployee(ctx, "bot_frontend")
				if err != nil {
					t.Fatal(err)
				}
				emp.Disabled = true
				if err = s.UpsertEmployee(ctx, emp); err != nil {
					t.Fatal(err)
				}
			case "permission":
				policy, err := s.ProjectPolicy(ctx, parent.ProjectID)
				if err != nil {
					t.Fatal(err)
				}
				policy.Capabilities = nil
				if err = s.PutProjectPolicy(ctx, policy); err != nil {
					t.Fatal(err)
				}
			}
			close(resume)
			if err := <-done; !errors.Is(err, want) {
				t.Fatal(err)
			}
			children, err := s.ChildStates(ctx, parent.ID)
			if err != nil || len(children) != expectedChildren {
				t.Fatal(children, err)
			}
			plans, err := s.TaskPlans(ctx, parent.ID)
			if err != nil || len(plans) != 0 {
				t.Fatal(plans, err)
			}
		})
	}
}

func TestDispatchRepeatedMemberCannotReuseNodeGrant(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ToolCapabilities = []string{"files"}
	if err = s.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	p := eightNodeDispatch()
	p.Tasks[0].Assessment = &WorkAssessment{Class: "routine", Reason: "inspect", RequiredTools: []string{"files"}}
	p.Tasks[7].ReadOnly = false
	p.Tasks[7].Assessment = &WorkAssessment{Class: "routine", Reason: "test", RequiredTools: []string{"shell"}}
	if _, err = e.DelegatePlan(ctx, parent.ID, p); err == nil || !strings.Contains(err.Error(), "lacks required tool group") {
		t.Fatal(err)
	}
	if rows, err := s.ChildStates(ctx, parent.ID); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
