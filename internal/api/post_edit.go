package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"botsteam/internal/diagnostics"
	"botsteam/internal/permissions"
)

// Registered before opening a workspace or taking leases, so the report runs
// after every release. Only a successful publication sets result.
type publishedEdit struct {
	path, before, after string
	existed, exact      bool
	result              map[string]any
}

func (p *publishedEdit) respond(ctx context.Context, s *Server, w http.ResponseWriter, run permissions.Run, callID string) {
	if p.result == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	p.result["diagnostics"] = p.diagnose(ctx, s, run, callID)
	writeJSON(w, http.StatusOK, p.result)
}

var editPrivacySlots = make(chan struct{}, 4)

func (p *publishedEdit) diagnose(ctx context.Context, s *Server, run permissions.Run, callID string) diagnostics.Result {
	edit := diagnostics.Edit{Path: p.path, Before: p.before, After: p.after, Existed: p.existed, Exact: p.exact}
	if !p.exact || permissions.ClassifyPath(p.path) != permissions.PathNormal || privatePath.MatchString(p.path) {
		edit.Private = true
		return diagnostics.Check(ctx, edit, unchangedEditLines)
	}
	// Large inputs can consume the budget just in the sensitivity filters.
	// Keep those bounded too, without letting a late worker publish observations.
	select {
	case editPrivacySlots <- struct{}{}:
	default:
		return diagnostics.Result{Status: "skipped", Reason: "busy"}
	}
	private := make(chan bool, 1)
	go func() {
		hidden := ctx.Err() != nil || privateEditText(p.before) || ctx.Err() != nil || privateEditText(p.after)
		<-editPrivacySlots
		private <- hidden
	}()
	select {
	case <-ctx.Done():
		return diagnostics.Result{Status: "skipped", Reason: "timeout"}
	case edit.Private = <-private:
		if ctx.Err() != nil {
			return diagnostics.Result{Status: "skipped", Reason: "timeout"}
		}
	}
	if !edit.Private && p.before != p.after && run.AllowsTool("test_impact") {
		p.result["impact_path"] = p.path
	}
	if !edit.Private && s.engine != nil {
		s.engine.ObservePublishedEdit(run.TaskID, run.RunID, callID, p.path, fileVersion([]byte(p.before)), fileVersion([]byte(p.after)), p.existed)
	}
	return diagnostics.Check(ctx, edit, unchangedEditLines)
}

func privateEditText(text string) bool {
	return credentialLine.MatchString(text) || opaqueToken.MatchString(text) || auditSecret(text)
}

func unchangedEditLines(before, after string) (map[int]int, bool) {
	ops, ok := myers(strings.Split(before, "\n"), strings.Split(after, "\n"))
	if !ok {
		return nil, false
	}
	lines := make(map[int]int)
	for _, op := range ops {
		if op.kind == ' ' {
			lines[op.b+1] = op.a + 1
		}
	}
	return lines, true
}
