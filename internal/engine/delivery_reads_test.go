package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/readbatch"
	"botsteam/internal/store"
)

func TestDeliveryReadCitationsAndBounds(t *testing.T) {
	var reads deliveryReads
	for _, path := range []string{"src/a.go", "src/b.go", "src/unlisted.go", ".env", "src/.hidden.go", "../escape.go", "/absolute.go", "credentials.json"} {
		reads.add(path, readbatch.Range{20, 99})
	}
	reads.add("wide.go", readbatch.Range{1, 2000})
	reads.add("src/b.go", readbatch.Range{110, 119})
	files := reads.cited("`src/a.go:21` and src/a.go#L32-L54, src/a.go:95-98. `src/b.go` wide.go .env src/.hidden.go ../escape.go /absolute.go credentials.json")
	raw, _ := json.Marshal(files)
	if string(raw) != `[{"path":"src/a.go","ranges":[[20,66],[83,99]]},{"path":"src/b.go","ranges":[[110,119]]}]` {
		t.Fatal(string(raw))
	}
	for _, body := range []string{"src/a.go:120", "src/a.go#L22-L101", "src/a.go:88-41", "src/a.go:0", "src/a.go:9999999999999999999999", "other/src/a.go", "src/a.go/something", "src/a.go?private", "https://host/src/a.go:44", "src/unread.go:4", "wide.go:2-400", strings.Repeat("x", 128<<10) + " src/a.go"} {
		if got := reads.cited(body); len(got) != 0 {
			t.Fatalf("unsafe or unsupported citation: %v", got)
		}
	}
}

func TestDeliveryReadObservationGates(t *testing.T) {
	for _, tc := range []string{"ok", "error", "unconfirmed", "pending", "duplicate", "nested", "edited"} {
		t.Run(tc, func(t *testing.T) {
			o := newObservedChanges(t.TempDir())
			o.reads = &deliveryReads{}
			id := "call"
			if tc == "nested" {
				id = "outer/call"
			}
			add := func(kind string) {
				raw, _ := json.Marshal(map[string]any{"type": kind, "toolCallId": id, "toolName": "read", "isError": tc == "error", "outcomeUnconfirmed": tc == "unconfirmed", "args": map[string]any{"path": "file.go", "offset": 8, "limit": 9}})
				o.record(kind, []byte(toolEventPayload(raw)))
			}
			add("tool_execution_start")
			if tc == "duplicate" {
				add("tool_execution_start")
			}
			if tc != "pending" {
				add("tool_execution_end")
			}
			if tc == "edited" {
				o.add("file.go")
			}
			if got := o.reads.cited("file.go"); (len(got) > 0) != (tc == "ok") {
				t.Fatal(got)
			}
		})
	}
	var r deliveryReads
	r.record("tool_execution_end", "read_batch", "call", false, []byte(`{"toolItems":[{"path":"a.go","status":"partial","lines":"11-14"},{"path":"b.go","status":"error","lines":"1-10"},{"path":"c.go","status":"ok","lines":"10-20, 80-90"}]}`))
	if got := r.cited("a.go b.go c.go:14 c.go:83"); len(got) != 1 || got[0].Path != "c.go" || len(got[0].Ranges) != 2 {
		t.Fatal(got)
	}
}

func TestLeaderReadBatchMergesOnlyVisibleCurrentReports(t *testing.T) {
	root := t.TempDir()
	state := func(id, path string, first, last int) childState {
		return childState{TaskID: id, readSource: &store.DeliveryVersion{Source: "post_tool_observation", HandoffRevision: 1, Workspace: shortHash(root), CitedReads: []readbatch.FileSpec{{Path: path, Ranges: []readbatch.Range{{first, last}}}}}}
	}
	states := []childState{state("one", "a.go", 1, 30), state("two", "a.go", 25, 55), state("three", "a.go", 101, 120), state("four", "hidden.go", 1, 10)}
	var ds []childDelivery
	for _, s := range states {
		ds = append(ds, childDelivery{TaskID: s.TaskID, Status: core.TaskCompleted, HandoffRevision: 1, Summary: "a.go"})
	}
	ds[0].Summary = "a.go hidden.go"
	want := `{"files":[{"path":"a.go","ranges":[[1,55],[101,120]]}]}`
	hint := leaderReadBatch(root, states, ds)
	if hint == nil {
		t.Fatal("no suggestion")
	}
	raw, _ := json.Marshal(hint.Read)
	if string(raw) != want {
		t.Fatal(string(raw))
	}
	for _, tc := range []string{"stale", "unknown", "changed", "failed", "revision", "no-summary", "omitted", "root", "budget"} {
		t.Run(tc, func(t *testing.T) {
			s, d, r := states[0], ds[0], root
			switch tc {
			case "stale", "unknown":
				s.Applicability = tc
			case "changed":
				s.PriorDelivery = "check_changed_scope_before_reuse"
			case "failed":
				d.Status = core.TaskFailed
			case "revision":
				d.HandoffRevision++
			case "no-summary":
				d.Summary = "omitted"
			case "omitted":
				d.TaskID = "different"
			case "root":
				r = t.TempDir()
			case "budget":
				d.Summary += " " + strings.Repeat("z", 12000)
			}
			if leaderReadBatch(r, []childState{s}, []childDelivery{d}) != nil {
				t.Fatal("ineligible hint")
			}
		})
	}
}

func TestDispatchReadScopeAndInvalidation(t *testing.T) {
	e, db, parent, _ := planFixture(t)
	ctx := t.Context()
	p, err := db.GetProject(ctx, parent.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := db.GetEmployee(ctx, "bot_frontend")
	if err != nil {
		t.Fatal(err)
	}
	member := core.Task{ID: "member", ProjectID: p.ID, ParentID: parent.ID, AssignedEmployeeID: worker.ID, Mode: core.ModeDirect, Title: "Inspect contract.go:22"}
	o := newObservedChanges(p.RootPath)
	o.dispatch = &dispatchReads{root: p.RootPath}
	start := []byte(`{"toolName":"read","toolCallId":"r","args":{"path":"contract.go","offset":"20","limit":"80"}}`)
	end := []byte(`{"toolName":"read","toolCallId":"r"}`)
	o.record("tool_execution_start", start)
	if o.dispatch.freeze(ctx, parent) != ctx {
		t.Fatal("pending read")
	}
	o.record("tool_execution_end", end)
	frozen := o.dispatch.freeze(ctx, parent)
	o.record("tool_execution_start", []byte(`{"toolName":"bash","toolCallId":"unknown"}`))
	if o.dispatch.freeze(ctx, parent) != ctx {
		t.Fatal("shell did not invalidate previous observations")
	}
	for _, tc := range []string{"ok", "read-only", "no-files", "wrong-parent", "wrong-project", "wrong-root", "acp", "review", "missing", "uncited", "private", "portable"} {
		t.Run(tc, func(t *testing.T) {
			c, task, emp, root := frozen, member, *worker, p.RootPath
			switch tc {
			case "read-only":
				task.ReadOnly = true
			case "no-files":
				emp.ToolCapabilities = []string{"shell"}
			case "wrong-parent":
				task.ParentID = "other"
			case "wrong-project":
				task.ProjectID = "other"
			case "wrong-root":
				root = t.TempDir()
			case "acp":
				emp.ProviderID = "antigravity-acp"
			case "review":
				task.Kind = core.TaskKindReview
			case "missing":
				c = WithMissingWorkspace(c, "offline")
			case "uncited":
				task.Title = "inspect"
			case "private":
				task.Title = ".env contract.go:180"
			}
			prompt, _, _, err := e.assemblePrompt(c, &task, p, &emp, root, tc == "portable")
			if err != nil {
				t.Fatal(err)
			}
			want := tc == "ok" || tc == "read-only"
			if strings.Contains(prompt.full, `"suggested_read_batch"`) != want || (prompt.dispatchHint != nil) != want {
				t.Fatal("wrong visibility")
			}
			if want && !strings.Contains(prompt.full, `[[20,34]]`) {
				t.Fatal("window escaped prior range")
			}
		})
	}
	for _, budget := range []deliveryHintBudget{{paths: map[string]bool{"contract.go": true}}, {lines: 239}, {bytes: 750}} {
		if dispatchHint(frozen, &member, p.RootPath, "", nil, &budget) != nil {
			t.Fatal("ignored dependency priority or budget")
		}
	}
}

func TestDeliveryReadVisibilityAndBudget(t *testing.T) {
	e, s, parent, _ := planFixture(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.GetProject(ctx, parent.ProjectID)
	must(err)
	emp, err := s.GetEmployee(ctx, "bot_frontend")
	must(err)
	dep := &core.Task{ID: "source", ProjectID: p.ID, ParentID: parent.ID, AssignedEmployeeID: "bot_designer", Title: "source", Mode: core.ModeDirect}
	must(s.CreateTask(ctx, dep))
	must(s.CreateRun(ctx, &core.Run{ID: "source-run", TaskID: dep.ID, EmployeeID: dep.AssignedEmployeeID, Status: core.RunRunning}))
	obs := newObservedChanges(p.RootPath)
	obs.reads = &deliveryReads{}
	for _, path := range []string{"a.go", "b.go", "c.go", "d.go", "e.go", "uncited.go"} {
		obs.reads.add(path, readbatch.Range{1, 120})
	}
	const reply = "Finding: a.go b.go c.go d.go e.go"
	_, _, err = e.persistAttemptOutcome(ctx, dep, attemptOutcome{runID: "source-run", employeeID: dep.AssignedEmployeeID, observed: obs, finalText: reply})
	must(err)
	leader, err := s.GetEmployee(ctx, parent.AssignedEmployeeID)
	must(err)
	for _, planned := range []bool{false, true} {
		target := *parent
		target.PlanFirst = planned
		prompt, _, _, err := e.assemble(ctx, &target, p, leader, p.RootPath)
		must(err)
		if !strings.Contains(prompt.full, `"suggested_read_batch":{"files":[{"path":"a.go"`) || strings.Contains(prompt.system, "suggested_read_batch") || strings.Contains(prompt.full, "uncited.go") {
			t.Fatal("missing or unsafe fresh leader batch", planned)
		}
		resume := e.resumeWithReads
		if planned {
			resume = e.structuredResume
		}
		update, cursor, err := resume(ctx, &target, nil, p.RootPath)
		must(err)
		if !strings.Contains(update, `"suggested_read_batch"`) || strings.Contains(update, `"cited_reads"`) {
			t.Fatal("missing or unsafe delta", planned)
		}
		next, _, err := resume(ctx, &target, cursor, p.RootPath)
		must(err)
		if strings.Contains(next, "suggested_read_batch") {
			t.Fatal("repeated acknowledged hints")
		}
	}
	for _, tc := range []string{"no-files", "no-planning", "review", "acp", "missing", "different-root"} {
		target, worker, root, c := *parent, *leader, p.RootPath, ctx
		switch tc {
		case "no-files":
			worker.ToolCapabilities = []string{"planning"}
		case "no-planning":
			worker.ToolCapabilities = []string{"files"}
		case "review":
			target.Kind = core.TaskKindReview
		case "acp":
			worker.ProviderID = "antigravity-acp"
		case "missing":
			c = WithMissingWorkspace(ctx, "offline")
		case "different-root":
			root = t.TempDir()
		}
		prompt, _, _, err := e.assemble(c, &target, p, &worker, root)
		must(err)
		if strings.Contains(prompt.full, "suggested_read_batch") {
			t.Fatal(tc)
		}
	}
	task := &core.Task{ID: "downstream", ProjectID: p.ID, ParentID: parent.ID, Channel: parent.Channel, ConversationID: parent.ConversationID, AssignedEmployeeID: emp.ID, Mode: core.ModeDirect, Title: "downstream", DependencyTaskIDs: []string{dep.ID}}
	for _, tc := range []string{"allowed", "no-files", "review", "different-root", "acp", "no-dependency"} {
		t.Run(tc, func(t *testing.T) {
			target, worker, root := *task, *emp, p.RootPath
			switch tc {
			case "no-files":
				worker.ToolCapabilities = []string{}
			case "review":
				target.Kind = core.TaskKindReview
			case "different-root":
				root = t.TempDir()
			case "acp":
				worker.ProviderID = "antigravity-acp"
			case "no-dependency":
				target.DependencyTaskIDs = nil
			}
			prompt, _, _, err := e.assemble(ctx, &target, p, &worker, root)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(prompt.full, "suggested_read_batch") != (tc == "allowed") || strings.Contains(prompt.full, "uncited.go") || strings.Contains(prompt.system, "suggested_read_batch") || strings.Contains(prompt.context, "suggested_read_batch") {
				t.Fatal("incorrect scope or cache prefix")
			}
			if tc != "allowed" {
				return
			}
			hint := prompt.dependencies[0].SuggestedRead
			if hint == nil || len(hint.Files) != 2 || hint.Files[1].Path != "b.go" {
				t.Fatal(hint)
			}
			bounded := boundDependencyMetadata(prompt.dependencies, 16)
			if bounded[0].SuggestedRead != nil || bounded[0].Reply != reply {
				t.Fatal("suggestion displaced the reply")
			}
		})
	}
}
