package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestSSHACPAttachmentRejectionRetainsDraft(t *testing.T) {
	ctx := context.Background()
	e, db, parent, _ := planFixtureAt(t, core.ModeLeader, "bot_leader", &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/project", RootIdentity: "stable", OS: "linux", Arch: "amd64"})
	p, err := db.GetProject(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := db.CreateConversation(ctx, p.ID, "attachments")
	if err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	a, err := db.CreateAttachment(ctx, core.AttachmentScope{ProjectID: p.ID, ConversationID: conv.ID, Channel: core.ChannelProject}, "note.txt", []byte("fixture body"))
	if err != nil {
		t.Fatal(err)
	}
	create := func(id string) error {
		return db.CreateDispatchTasks(ctx, []*core.Task{{ID: id, ProjectID: p.ID, ConversationID: conv.ID, AssignedEmployeeID: emp.ID, Title: "test", Mode: core.ModeDirect, AttachmentIDs: []string{a.ID}}}, "")
	}
	acpModel := core.ModelSelection{ProviderID: core.ACPProviderID, ModelID: "agy-fixture", ThinkingLevel: "off"}
	if _, err = db.UpdateConversationModel(ctx, conv.ID, p.ID, emp.ID, 0, &acpModel); err != nil {
		t.Fatal(err)
	}
	if err = create("override"); !errors.Is(err, core.ErrSSHACPAttachments) {
		t.Fatalf("override with attachment: %v", err)
	}
	if _, err = db.UpdateConversationModel(ctx, conv.ID, p.ID, emp.ID, 1, nil); err != nil {
		t.Fatal(err)
	}
	pi := core.ModelSelection{ProviderID: emp.ProviderID, ModelID: emp.ModelID, ThinkingLevel: "off"}
	emp.ProviderID, emp.ModelID = acpModel.ProviderID, acpModel.ModelID
	if err = db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	if err = create("primary"); !errors.Is(err, core.ErrSSHACPAttachments) {
		t.Fatalf("primary with attachment: %v", err)
	}
	if _, err = db.UpdateConversationModel(ctx, conv.ID, p.ID, emp.ID, 2, &pi); err != nil {
		t.Fatal(err)
	}
	if err = create("pi"); err != nil {
		t.Fatalf("draft was lost or valid Pi override rejected: %v", err)
	}
	task, err := db.GetTask(ctx, "pi")
	if err != nil || len(task.Attachments) != 1 {
		t.Fatal(task, err)
	}
	if got := e.fallbackAdmission(&job{ctx: ctx}, task, p, emp); got != "antigravity_ssh_attachments_unsupported" {
		t.Fatalf("fallback: %q", got)
	}
}

func TestDelegatedFallbackRequiresAuthorizedAssignment(t *testing.T) {
	ctx := context.Background()
	e, db, parent, _ := planFixtureAt(t, core.ModeLeader, "bot_leader", &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: "fixture", CanonicalRoot: "/project", RootIdentity: "stable", OS: "linux", Arch: "amd64"})
	p, err := db.GetProject(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	emp, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	emp.ToolCapabilities = []string{"files", "browser"}
	emp.FallbackProviderID, emp.FallbackModelID = core.ACPProviderID, "fixture"
	if err = db.UpsertEmployee(ctx, emp); err != nil {
		t.Fatal(err)
	}
	e.opts.ACPTransport = func(func(string) string) piruntime.TransportFactory { return nil }
	e.opts.SSHMCPAvailable = func() bool { return true }
	leads := acpRootContext(context.WithValue(ctx, interactiveMacKey{}, true), parent, p)
	child := &core.Task{ID: "child", ParentID: parent.ID, Mode: core.ModeDirect}
	backup := *emp
	backup.ProviderID, backup.ModelID = emp.FallbackProviderID, emp.FallbackModelID
	for _, tc := range []struct {
		name            string
		request, jobCtx context.Context
		workflow        bool
		group           string
		want            bool
	}{{"files", leads, leads, false, "files", true}, {"raw", ctx, leads, false, "files", false}, {"background", leads, ctx, false, "files", false}, {"workflow", leads, leads, true, "files", false}, {"browser", leads, leads, false, "browser", false}} {
		t.Run(tc.name, func(t *testing.T) {
			target, err := e.delegationEmployee(tc.request, parent, &job{ctx: tc.jobCtx}, emp.ID, tc.workflow, &WorkAssessment{RequiredTools: []string{tc.group}})
			if err != nil {
				t.Fatal(err)
			}
			j := &job{ctx: acpChildContext(tc.jobCtx, child, target.allowACP)}
			if got := e.fallbackAdmission(j, child, p, &backup); (got == "") != tc.want {
				t.Fatalf("admission=%q", got)
			}
			sibling := *child
			sibling.ID = "other"
			if e.fallbackAdmission(j, &sibling, p, &backup) == "" {
				t.Fatal("sibling borrowed child grant")
			}
		})
	}
}

func TestSteerFollowsActiveProvider(t *testing.T) {
	for _, to := range []string{"fixture", core.ACPProviderID} {
		t.Run(to, func(t *testing.T) {
			e, _, root, j := planFixtureAs(t, core.ModeDirect, "bot_frontend")
			from := core.ACPProviderID
			if to == core.ACPProviderID {
				from = "fixture"
			}
			e.mu.Lock()
			j.admitted = &core.Employee{ProviderID: from}
			j.runProvider = to
			e.mu.Unlock()
			e.TaskView(root)
			if root.SteerAfterTurn {
				t.Fatal("wrong UI mode")
			}
			r, err := e.SteerTask(context.Background(), root.ID, SteerRequest{Message: "follow up"})
			if err != nil || r == nil || r.Status != "queued" {
				t.Fatal(r, err)
			}
		})
	}
}

func TestFallbackRespectsLoopPromptBudget(t *testing.T) {
	for _, late := range []bool{false, true} {
		name := "remaining"
		if late {
			name = "exhausted"
		}
		t.Run(name, func(t *testing.T) {
			if late {
				t.Setenv("BOTSTEAM_TEST_LOOP_CONTINUE", "1")
			}
			e, db, _, trace := fallbackFixture(t, "offline-model", "429 rate limit")
			task, err := e.SubmitTask(context.Background(), SubmitTaskRequest{ProjectID: "proj_botsteam", Mode: core.ModeDirect, Title: "loop fixture", Description: "do fixture work", Loop: &core.LoopConfig{Criteria: "fixture met", MaxRounds: 2}})
			if err != nil {
				t.Fatal(err)
			}
			awaitTask(t, db, task.ID)
			runs := trace()
			want := "gpt-backup"
			if late {
				want = "offline-model"
			}
			if len(runs) != 2 || runs[0].Model != "offline-model" || runs[1].Model != want {
				t.Fatalf("model sequence: %+v", runs)
			}
			switched, skipped, _ := fallbackEvents(t, db, task.ID)
			if late && (len(switched) != 0 || skipped != 1) || !late && (len(switched) != 1 || skipped != 0) {
				t.Fatalf("switch=%d skipped=%d", len(switched), skipped)
			}
			events, err := db.ListEvents(context.Background(), task.ID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			var rounds []int
			for _, ev := range events {
				if ev.Type == "loop_round" {
					var r struct{ Round int }
					if err = json.Unmarshal([]byte(ev.Payload), &r); err != nil {
						t.Fatal(err)
					}
					rounds = append(rounds, r.Round)
				}
			}
			if !slices.Equal(rounds, []int{1, 2}) {
				t.Fatalf("rounds=%v", rounds)
			}
		})
	}
}
