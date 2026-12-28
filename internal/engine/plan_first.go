package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

var errPlanMode = errors.New("plan_first_unsupported_mode")
var errPlanTeam = errors.New("plan_first_team_only")
var requestPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type planningKey struct{}
type planningRun struct {
	root, run string
	revision  int
	proof     *planningProof
	directory store.PlanDirectory
}
type planningProof struct {
	challenge string
	ready     chan struct{}
	once      sync.Once
}

func newPlanningProof() *planningProof {
	return &planningProof{challenge: rand.Text(), ready: make(chan struct{})}
}
func ConfirmPlanningReady(ctx context.Context, challenge string, tools []string) bool {
	m, ok := ctx.Value(planningKey{}).(planningRun)
	if !ok || m.proof == nil || challenge != m.proof.challenge || ctx.Err() != nil {
		return false
	}
	seen := map[string]bool{}
	for _, name := range tools {
		if !PlanningTool(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	if !seen["delegate_tasks"] || !seen["team_list"] {
		return false
	}
	m.proof.once.Do(func() { close(m.proof.ready) })
	return true
}

func PlanningContext(ctx, authority context.Context, root, run string) (context.Context, bool) {
	if authority == nil {
		return ctx, false
	}
	m, ok := authority.Value(planningKey{}).(planningRun)
	if !ok {
		return ctx, false
	}
	if m.root != root || m.run != run || authority.Err() != nil {
		return nil, true
	}
	return context.WithValue(ctx, planningKey{}, m), true
}
func PlanningTool(name string) bool {
	return permissions.ReviewTool(name) || name == "team_list" || name == "delegate_tasks"
}
func (e *Engine) planAdmission(ctx context.Context, p *core.Project, id string, req SubmitTaskRequest) error {
	emp, err := e.dispatchEmployee(ctx, id)
	if err != nil {
		return err
	}
	if req.ConversationID != "" {
		c, err := e.store.GetConversation(ctx, req.ConversationID)
		if err != nil {
			return err
		}
		if c != nil && c.ProjectID == p.ID {
			if c.LoopID != "" {
				return errPlanMode
			}
			if sel, ok := c.ModelOverrides[id]; ok {
				emp = employeeWithModel(emp, sel)
			}
		}
	}
	if emp.IsACPEmployee() {
		return store.ErrPlanACP
	}
	if len(req.AttachmentIDs) > 0 || e.opts.PrepareRun == nil || !core.AllowsToolCapability(emp.ToolCapabilities, "planning") {
		return store.ErrPlanReadonly
	}
	return nil
}
func (e *Engine) planEvidence(ctx context.Context, root string, r *PlanReceipt, work []PlannedWork, directory store.PlanDirectory) (string, string, error) {
	preview := *r
	preview.Tasks = append([]PlanNode(nil), r.Tasks...)
	var members, deps []string
	for i := range preview.Tasks {
		n := &preview.Tasks[i]
		members = append(members, n.EmployeeID)
		n.TaskID = ""
		if i < len(work) {
			n.Description = work[i].Description
			n.External = work[i].DependencyTaskIDs
			deps = append(deps, n.External...)
		} else {
			n.Description = scopedReviewBrief(n.ReviewScope)
		}
	}
	raw, err := json.Marshal(preview)
	if err != nil {
		return "", "", err
	}
	binding, err := e.store.PlanBinding(ctx, root, members, deps, directory)
	return string(raw), binding, err
}

// Preview nodes have no task IDs. Match the exact serialized length of core.NewID("task") without allocating any IDs.
func checkPlanReceiptSize(receipt *PlanReceipt) error {
	projected := *receipt
	projected.Tasks = append([]PlanNode(nil), receipt.Tasks...)
	for i := range projected.Tasks {
		projected.Tasks[i].TaskID = "task_0000000000000000"
	}
	raw, err := json.Marshal(projected)
	if err != nil {
		return err
	}
	if len(raw) > store.MaxTaskPlanBytes {
		return errors.New("plan_receipt_too_large: team_plan exceeds 64 KiB; reduce paths or shared context")
	}
	return nil
}
func checkDecision(d store.Draft, x store.PlanDecision) error {
	if d.State != "awaiting_confirmation" || x.ID != d.ID || x.Revision != d.Revision || x.Digest != d.Digest {
		return store.ErrPlanRevision
	}
	if x.Action != "revise" {
		if (x.Action != "cancel" && x.Action != "approve") || len(x.Comments) > 0 {
			return store.ErrPlanInvalid
		}
		return nil
	}
	var p PlanReceipt
	if len(x.Comments) == 0 || len(x.Comments) > 24 || json.Unmarshal(d.Preview, &p) != nil {
		return store.ErrPlanInvalid
	}
	keys := map[string]bool{}
	for _, n := range p.Tasks {
		keys[n.Key] = true
	}
	count := 0
	for _, c := range x.Comments {
		count += utf8.RuneCountInString(c.Text)
		if !keys[c.Key] || strings.TrimSpace(c.Text) == "" || count > 12000 {
			return store.ErrPlanInvalid
		}
	}
	return nil
}

type planBarrier struct {
	ready chan struct{}
	err   error
}
type activation struct {
	parent    *job
	draft     store.Draft
	decision  store.PlanDecision
	hash      string
	result    *store.PlanResponse
	target    *core.ExecutionTarget
	directory store.PlanDirectory
}

func (e *Engine) DecidePlan(ctx context.Context, root string, x store.PlanDecision) (*store.PlanResponse, error) {
	submittedAt := time.Now()
	if !requestPattern.MatchString(x.RequestID) || x.Revision < 1 || x.ID == "" || !digestPattern.MatchString(x.Digest) {
		return nil, store.ErrPlanInvalid
	}
	raw, _ := json.Marshal(x)
	hash := store.PlanHash(string(raw))
	if old, err := e.store.PlanResponse(ctx, root, x.RequestID, hash); old != nil || err != nil {
		return old, err
	}
	var target *core.ExecutionTarget
	var targetErr error
	var directory store.PlanDirectory
	if x.Action == "approve" {
		target, targetErr = e.ResolveTaskTarget(ctx, root)
		if targetErr == nil {
			task, loadErr := e.store.GetTaskIdentity(ctx, root)
			if loadErr != nil || task == nil {
				return nil, store.ErrPlanRevision
			}
			project, loadErr := e.store.GetProject(ctx, task.ProjectID)
			if loadErr != nil || project == nil || core.LocalRootUnavailable(project) != nil {
				targetErr = store.ErrPlanStale
			} else if !remoteProject(project) {
				path := project.RootPath
				if target != nil {
					path = target.Root
				}
				directory, targetErr = planningDirectory(path)
			}
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if old, err := e.store.PlanResponse(ctx, root, x.RequestID, hash); old != nil || err != nil {
		return old, err
	}
	if e.closed || e.initErr != nil {
		return nil, ErrClosed
	}
	drafts, err := e.store.Drafts(ctx, root)
	if err != nil {
		return nil, err
	}
	if len(drafts) == 0 {
		return nil, store.ErrPlanRevision
	}
	d := drafts[0]
	if err = checkDecision(d, x); err != nil {
		return nil, err
	}
	if e.fencedLocked(d.Project, d.Conversation) || e.jobs[root] != nil {
		return nil, ErrProjectStopping
	}
	t, err := e.store.GetTask(ctx, root)
	if err != nil || t == nil || t.Status != core.TaskPending || t.Control.UserInterrupted || t.Control.DispatchPaused {
		return nil, store.ErrPlanStale
	}
	if x.Action == "cancel" {
		out, err := e.store.DecidePlan(ctx, d, x, hash, nil, "")
		if err == nil {
			e.notifyTaskLocked(root)
			e.signalLocked()
			e.publishPlanEvents(root, x.Revision)
		}
		return out, err
	}
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil || p == nil || p.LeaderEmployeeID != t.AssignedEmployeeID || targetErr != nil || e.chatCompactingLocked(t) {
		return nil, store.ErrPlanStale
	}
	emp, err := e.dispatchEmployee(ctx, t.AssignedEmployeeID)
	if err != nil || emp.Role != "leader" || !core.AllowsToolCapability(emp.ToolCapabilities, "planning") {
		return nil, store.ErrPlanStale
	}
	selection, err := e.store.TaskModelSelection(ctx, t.ID)
	if err != nil || selection != nil && core.IsACPProvider(selection.ProviderID) || selection == nil && emp.IsACPEmployee() {
		return nil, store.ErrPlanStale
	}
	if e.opts.PrepareRun == nil {
		return nil, store.ErrPlanReadonly
	}
	parentCtx := acpRootContext(ctx, t, p)
	if x.Action == "revise" {
		out, err := e.store.DecidePlan(ctx, d, x, hash, nil, "")
		if err != nil {
			return nil, err
		}
		e.publishPlanEvents(root, x.Revision)
		j := e.newJobLocked(parentCtx, t)
		j.admitted = emp
		j.planning = out.Next
		input, _ := json.Marshal(map[string]any{"original_goal": t.Title, "description": t.Description, "previous_plan": d.Preview, "comments": x.Comments})
		j.revisionInput = string(input)
		go e.run(j)
		return out, nil
	}
	var plan DelegationPlan
	if json.Unmarshal([]byte(d.Plan), &plan) != nil {
		return nil, store.ErrPlanStale
	}
	j := e.newJobLocked(parentCtx, t)
	j.admitted = emp
	j.approved = true
	a := &activation{parent: j, draft: d, decision: x, hash: hash, target: target, directory: directory}
	_, err = e.delegatePlanLocked(parentCtx, root, func(*core.Task) (DelegationPlan, *WorkflowRunRef, error) { return plan, nil, nil }, a, submittedAt)
	if err != nil {
		delete(e.jobs, root)
		e.notifyTaskLocked(root)
		j.cancel()
		close(j.done)
		if a.result != nil || errors.Is(err, store.ErrPlanRevision) {
			return nil, err
		}
		return nil, store.ErrPlanStale
	}
	return a.result, nil
}
func (e *Engine) activatePlan(ctx context.Context, a *activation, p *core.Project, t *core.Task, tasks []*core.Task, members map[string]*core.Employee, grants map[string]bool, r *PlanReceipt, payload string, submittedAt time.Time) (*PlanReceipt, error) {
	var err error
	a.result, err = e.store.DecidePlan(ctx, a.draft, a.decision, a.hash, tasks, payload)
	if err != nil {
		return nil, err
	}
	e.publishPlanEvents(t.ID, a.draft.Revision)
	barrier := &planBarrier{ready: make(chan struct{})}
	a.parent.barrier = barrier
	locations := &dispatchSnapshot{parent: t.ID, project: t.ProjectID}
	childCtx := context.WithValue(a.parent.ctx, dispatchReadKey{}, locations)
	for _, task := range tasks {
		j := e.newJobLocked(acpChildContext(childCtx, task, grants[task.ID]), task)
		j.submittedAt = submittedAt
		j.admitted = members[task.AssignedEmployeeID]
		j.barrier = barrier
		if !j.admitted.IsACPEmployee() {
			j.timings = &phaseClock{}
		}
		go e.run(j)
	}
	go func() {
		root := p.RootPath
		if a.target != nil {
			root = a.target.Root
		}
		if !remoteProject(p) {
			ctx, stop := context.WithTimeout(a.parent.ctx, 3*time.Second)
			actual, err := planningDirectory(root)
			if err == nil && actual == a.directory {
				err = captureBoundary(ctx, e.store, t, root, "before")
			} else {
				err = store.ErrPlanStale
			}
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			stop()
			if err != nil && !errors.Is(err, gitref.ErrNotGit) {
				barrier.err = err
			} else if deliveryCitation.MatchString(a.draft.Plan) {
				// Publish to all children at the existing barrier, outside Engine.mu.
				locations.root = actual.Path
				locations.reads = e.approvedDispatchReads(a.parent.ctx, a.draft)
			}
		}
		close(barrier.ready)
		e.run(a.parent)
	}()
	return r, nil
}
func (e *Engine) publishPlanEvents(root string, revision int) {
	ctx, stop := e.cleanupContext()
	defer stop()
	events, err := e.store.PlanEvents(ctx, root, revision)
	if err == nil {
		for i := range events {
			e.publishCommittedEvent(&events[i])
		}
	}
}
