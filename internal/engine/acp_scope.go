package engine

import (
	"context"
	"runtime"

	"botsteam/internal/core"
)

type interactiveMacKey struct{}
type acpScopeKey struct{}
type acpScope struct {
	task, parent string
	leader       bool
}

// InteractiveWorkbenchRequest marks an authenticated workbench request on a supported host.
// A paired phone or remote browser may submit it; execution still stays here.
// Neither JSON request fields nor runtime tokens can grant it.
func InteractiveWorkbenchRequest(ctx context.Context) context.Context {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return ctx
	}
	return context.WithValue(ctx, interactiveMacKey{}, true)
}

// InteractiveMacRequest is kept for existing callers of the old name.
func InteractiveMacRequest(ctx context.Context) context.Context {
	return InteractiveWorkbenchRequest(ctx)
}

func interactiveWorkbench(ctx context.Context) bool { return ctx.Value(interactiveMacKey{}) == true }
func scopeOf(ctx context.Context) acpScope {
	s, _ := ctx.Value(acpScopeKey{}).(acpScope)
	return s
}
func acpRootContext(request context.Context, t *core.Task, p *core.Project) context.Context {
	base := context.Background() // request cancellation is not task cancellation
	if !interactiveWorkbench(request) || p == nil || t.ParentID != "" || t.Kind != "" || t.Loop != nil {
		return base
	}
	// Scope follows the user's live workbench turn, not the coordinator's
	// model provider or the project's storage location. SSH tool access is
	// separately bound to each Run by the remote MCP host.
	return context.WithValue(base, acpScopeKey{}, acpScope{task: t.ID, leader: t.Mode == core.ModeLeader && t.AssignedEmployeeID == p.LeaderEmployeeID})
}
func (s acpScope) leads(t *core.Task) bool {
	return s.leader && s.task != "" && t.ID == s.task && t.ParentID == "" && t.Mode == core.ModeLeader && t.Kind == "" && t.Loop == nil
}

// Runtime tools carry an authenticated task ID, not a local UI session. Give
// just this Leader callback its job's grant; remote REST delegation gets none.
func (e *Engine) acpToolContext(ctx context.Context, t *core.Task) context.Context {
	e.mu.Lock()
	defer e.mu.Unlock()
	if j := e.jobs[t.ID]; j != nil && j.ctx.Err() == nil {
		if s := scopeOf(j.ctx); s.leads(t) {
			return context.WithValue(ctx, acpScopeKey{}, s)
		}
	}
	return ctx
}

// Bind the grant to this one admitted child, not every job under the Leader.
func acpChildContext(parent context.Context, t *core.Task, allowACP bool) context.Context {
	s := scopeOf(parent)
	review := t.Kind == core.TaskKindReview && t.ReadOnly
	if allowACP && s.leader && s.task != "" && s.task == t.ParentID && t.Mode == core.ModeDirect && (t.Kind == "" || review) && t.Loop == nil {
		return context.WithValue(parent, acpScopeKey{}, acpScope{task: t.ID, parent: t.ParentID})
	}
	return parent
}
