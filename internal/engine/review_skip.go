package engine

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/store"
)

type reviewEvidence struct {
	Before                 store.TurnBoundary
	NonGit, Idle, Complete bool
	Versions               map[string]store.DeliveryVersion
	Direct                 map[string]store.FileObservation
}

func (e *Engine) reviewRoot(ctx context.Context, t *core.Task) (string, error) {
	p, err := e.store.GetProject(ctx, t.ProjectID)
	if err != nil || p == nil || remoteProject(p) || core.IsDirectorylessProject(p) {
		return "", err
	}
	target, err := e.ResolveTaskTarget(ctx, t.ID)
	if err != nil {
		return "", err
	}
	root := p.RootPath
	if target != nil {
		root = target.Root
		if e.opts.PreviewActive != nil && e.opts.PreviewActive(target.Ref.BindingID, target.Ref.Generation) {
			return "", nil
		}
	}
	if !filepath.IsAbs(root) {
		return "", nil
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", nil
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	return filepath.Clean(root), nil
}

// No Git or workspace resolution here: the last read also runs under the
// admission mutex, closing the gap between checking deliveries and settlement.
func (e *Engine) reviewEvidence(ctx context.Context, t *core.Task, root string) (*reviewEvidence, error) {
	busy, writes, err := e.store.ReviewActivity(ctx, t.ProjectID, t.ParentID, t.ID)
	if err != nil || busy {
		return nil, err
	}
	deps, _, err := e.store.DependencyDeliveries(ctx, t, false)
	if err != nil || len(deps) == 0 {
		return nil, err
	}
	versions, err := e.store.ChildDeliveryVersions(ctx, t.ParentID)
	if err != nil {
		return nil, err
	}
	unsafe, err := e.store.HasUnsafeEffects(ctx, t.ParentID)
	if err != nil {
		return nil, err
	}
	for _, id := range []string{t.ParentID, t.ID} {
		control, err := e.store.TaskControl(ctx, id)
		if err != nil {
			return nil, err
		}
		if control != nil && (control.UserInterrupted || control.BlockedBy != "" || control.DispatchPaused) {
			return nil, nil
		}
	}
	for _, other := range versions {
		if len(other.Files) != 0 {
			writes = true
		}
	}
	ref, err := e.store.TaskExecution(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	parent, err := e.store.TaskExecution(ctx, t.ParentID)
	if err != nil || parent != ref {
		return nil, err
	}
	b, err := e.store.ReviewBefore(ctx, t.ParentID)
	missing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !missing {
		return nil, err
	}
	rev, err := e.store.ProjectBindingRevision(ctx, t.ProjectID)
	if err != nil {
		return nil, err
	}
	if !missing && (b.Binding != rev || b.Identity == "" || b.Index == "" || b.Head == "" || len(b.Tree) != 40) {
		return nil, nil
	}
	b.Binding = rev
	v := &reviewEvidence{Before: b, NonGit: missing, Idle: !writes && !unsafe && !reviewHasWork(deps), Complete: !unsafe, Versions: versions, Direct: map[string]store.FileObservation{}}
	for _, dep := range deps {
		actual, err := e.store.TaskExecution(ctx, dep.ID)
		if err != nil || actual != ref || dep.ParentID != t.ParentID {
			return nil, err
		}
		d, ok := versions[dep.ID]
		if !ok || dep.Handoff == nil || d.HandoffRevision != dep.Handoff.Revision || d.Workspace != shortHash(root) || d.Source != "post_tool_observation" {
			v.Complete = false
			continue
		}
		if !d.PathsComplete || d.EffectScope != "native_files" {
			v.Complete = false
		}
		for _, f := range d.Files {
			v.Direct[f.Path] = f
			v.Idle = false
		}
	}
	v.Idle = v.Idle && v.Complete
	return v, nil
}

func (v *reviewEvidence) candidate(ctx context.Context, root, parent string) (string, bool) {
	if v.NonGit {
		return "", gitref.ConfirmNonGit(ctx, root)
	}
	st, err := gitref.InspectRestore(ctx, root)
	b := v.Before
	if err != nil || st.Identity != b.Identity || st.Head != b.Head || st.Index != b.Index {
		return "", false
	}
	tree, err := gitref.ReviewCandidate(ctx, root, parent)
	if err != nil {
		return "", false
	}
	current, ok := gitref.ResolveRef(ctx, root, gitref.RefPrefix+parent+"/before^{tree}")
	after, err := gitref.InspectRestore(ctx, root)
	return tree, ok && current == b.Tree && err == nil && after == st
}

// A lease is a count, not a lock. Reject other local lanes (including aliases)
// and detect even a short-lived intervening run by its release notification.
func (e *Engine) reviewQuietLocked(t *core.Task, root string, attempt bool) bool {
	if leader := e.jobs[t.ParentID]; leader != nil && (core.IsACPProvider(leader.runProvider) || leader.admitted.IsACPEmployee()) {
		return false
	}
	for lane, l := range e.roots {
		if filepath.IsAbs(lane) && (!attempt || lane != root || l.count != 1) {
			return false
		}
	}
	return true
}

func (e *Engine) reviewWindow(ctx context.Context, t *core.Task, root string, attempt bool, prepare func(context.Context, *reviewEvidence, string) bool, commit func() error) error {
	if e.opts.ReviewProbe == nil || root == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, id := range t.DependencyTaskIDs {
		e.mu.Lock()
		j := e.jobs[id]
		e.mu.Unlock()
		if j != nil {
			select {
			case <-j.done:
			case <-ctx.Done():
				return nil
			}
		}
	}
	var authoritative error
	committed := false
	err := e.opts.ReviewProbe(ctx, t, root, func() error {
		e.mu.Lock()
		epoch, quiet := e.changed, e.reviewQuietLocked(t, root, attempt)
		e.mu.Unlock()
		if !quiet {
			return nil
		}
		v, err := e.reviewEvidence(ctx, t, root)
		if err != nil {
			authoritative = err
			return err
		}
		if v == nil || v.NonGit && attempt || !attempt && !v.Idle && (!e.opts.ReviewChecks || !v.Complete || v.NonGit) {
			return nil
		}
		tree, ok := v.candidate(ctx, root, t.ParentID)
		if !ok || !prepare(ctx, v, tree) {
			return nil
		}
		if next, ok := v.candidate(ctx, root, t.ParentID); !ok || tree != next {
			return nil
		}
		if actual, err := e.reviewRoot(ctx, t); err != nil || actual != root {
			authoritative = err
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if epoch != e.changed || !e.reviewQuietLocked(t, root, attempt) || ctx.Err() != nil {
			return nil
		}
		current, err := e.reviewEvidence(ctx, t, root)
		if err != nil {
			authoritative = err
			return err
		}
		if !reflect.DeepEqual(v, current) || ctx.Err() != nil {
			return nil
		}
		committed = true
		authoritative = commit()
		return authoritative
	})
	if !committed && ctx.Err() != nil && errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return authoritative
}

func (e *Engine) skipIdleReview(ctx context.Context, t *core.Task) (bool, error) {
	if t.Kind != core.TaskKindReview || e.opts.ReviewProbe == nil {
		return false, nil
	}
	view, err := e.loadPlanView(ctx, t.ParentID)
	if err != nil {
		return false, err
	}
	node := view.byID[t.ID]
	if node.Kind != core.TaskKindReview || node.ReviewScope != "changes" || node.EmployeeID != t.AssignedEmployeeID {
		return false, nil
	}
	root, err := e.reviewRoot(ctx, t)
	if err != nil || root == "" {
		return false, err
	}
	var renderer ReviewRenderer
	probe := context.WithValue(ctx, reviewRendererKey{}, &renderer)
	settled := false
	checkStatus := "unknown"
	clean := false
	summary := reviewSkippedPrefix + " No upstream write/edit or shell activity was observed; the reviewer model was not started."
	status, rs := core.TaskCompleted, core.RunSettled
	err = e.reviewWindow(probe, t, root, false, func(window context.Context, v *reviewEvidence, tree string) bool {
		if v.Idle {
			return tree == v.Before.Tree
		}
		if !e.opts.ReviewChecks || !v.Complete || renderer == nil {
			return false
		}
		issue, known := e.reviewSyntaxFailure(window, t, root, v, tree, renderer)
		if !known {
			return false
		}
		if issue == "" {
			clean = true
			return true
		}
		summary = issue
		status, rs = core.TaskFailed, core.RunFailed
		return true
	}, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if clean {
			checkStatus = "checked"
			return nil
		}
		h := BuildHandoff(t.ID, t.AssignedEmployeeID, "", summary, "", nil, "No reviewer verdict; semantic review was not performed.", "", 1)
		settled = true
		return e.store.FinalizeTask(ctx, t.ID, "", status, rs, summary, "", h)
	})
	if !settled && ctx.Err() != nil {
		return false, ctx.Err()
	}
	if e.opts.ReviewChecks && !settled && err == nil {
		err = e.emit(ctx, t.ID, "", "review_check", `{"source":"go/parser","status":"`+checkStatus+`"}`)
	}
	return settled, err
}
