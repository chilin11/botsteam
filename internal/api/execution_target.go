package api

import (
	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

type workspaceSelector struct {
	ConversationID    string `json:"conversation_id"`
	BindingID         string `json:"binding_id"`
	Generation        int64  `json:"generation"`
	SelectionRevision int64  `json:"selection_revision"`
	TaskID            string `json:"task_id"`
}

func hasSelector(q url.Values) bool {
	return q.Has("binding_id") || q.Has("generation") || q.Has("selection_revision")
}
func (x workspaceSelector) attach(r *http.Request) error {
	if x == (workspaceSelector{}) {
		return nil
	}
	q := r.URL.Query()
	if hasSelector(q) || q.Has("task_id") {
		return store.ErrExecutionSelection
	}
	if x.ConversationID != "" {
		q.Set("conversation_id", x.ConversationID)
	}
	if x.TaskID != "" {
		q.Set("task_id", x.TaskID)
	}
	if x.BindingID != "" || x.Generation != 0 || x.SelectionRevision != 0 {
		q.Set("binding_id", x.BindingID)
		q.Set("generation", strconv.FormatInt(x.Generation, 10))
		q.Set("selection_revision", strconv.FormatInt(x.SelectionRevision, 10))
	}
	r.URL.RawQuery = q.Encode()
	return nil
}
func (s *Server) viewTarget(r *http.Request, project string) (*core.ExecutionTarget, error) {
	q := r.URL.Query()
	ctx := r.Context()
	task := q.Get("task_id")
	conv := q.Get("conversation_id")
	if !hasSelector(q) && task == "" {
		return nil, nil
	}
	if s.engine == nil || s.store == nil {
		return nil, store.ErrExecutionChanged
	}
	var target *core.ExecutionTarget
	if task != "" {
		t, err := s.store.GetTask(ctx, task)
		if err != nil || t == nil || t.ProjectID != project || conv != "" && t.ConversationID != conv {
			return nil, store.ErrExecutionTask
		}
		target, err = s.engine.ResolveTaskTarget(ctx, task)
		if err != nil {
			return nil, err
		}
		if !hasSelector(q) {
			return target, nil
		}
		if target == nil {
			return nil, store.ErrExecutionTask
		}
	}
	gen, err := strconv.ParseInt(q.Get("generation"), 10, 64)
	if err != nil || gen <= 0 {
		return nil, store.ErrExecutionSelection
	}
	rev, err := strconv.ParseInt(q.Get("selection_revision"), 10, 64)
	if err != nil || rev <= 0 || conv == "" || q.Get("binding_id") == "" {
		return nil, store.ErrExecutionSelection
	}
	ref := core.ExecutionRef{BindingID: q.Get("binding_id"), Generation: gen, SelectionRevision: rev}
	if target != nil {
		if target.Ref.BindingID != ref.BindingID || target.Ref.Generation != gen || target.Ref.SelectionRevision != rev {
			return nil, store.ErrExecutionTask
		}
		return target, nil
	}
	return s.engine.ResolveViewTarget(ctx, project, conv, ref)
}
func (s *Server) viewRoot(r *http.Request, project string) (string, error) {
	target, err := s.viewTarget(r, project)
	if err != nil {
		return "", err
	}
	if target != nil {
		return target.Root, nil
	}
	return s.projectRoot(r, project)
}
func (s *Server) validateRunRoot(ctx context.Context, run permissions.Run) error {
	expected, managed := engine.PreparedExecution(run.Context)
	if !managed {
		return nil
	}
	if s.engine == nil || expected.Root != run.Root || expected.ProjectID != run.ProjectID || expected.Ref.ProjectBindingRevision != run.BindingRevision {
		return store.ErrExecutionLease
	}
	live, err := s.engine.ResolveRunTarget(ctx, run.RunID)
	if err != nil || live == nil || *live != expected {
		return store.ErrExecutionLease
	}
	return nil
}
func managedServiceKey(id string, generation int64) string {
	return "wt:" + id + ":" + strconv.FormatInt(generation, 10)
}
func ManagedPreviewActive(id string, generation int64) bool {
	st := localPreviews.Status(managedServiceKey(id, generation))
	return st.Running || st.Cleanup == "unknown"
}
func (s *Server) scopedPreview(target core.ExecutionTarget, name string) string {
	return s.previewCapability(target, name, "")
}
func (s *Server) previewCapability(target core.ExecutionTarget, name, runID string) string {
	ref := target.Ref
	parts := []string{target.ProjectID, ref.BindingID, strconv.FormatInt(ref.Generation, 10), strconv.FormatInt(ref.SelectionRevision, 10)}
	token := s.previewToken("wt-v1\x00" + target.ConversationID + "\x00" + strings.Join(parts, "\x00") + "\x00" + runID)
	if runID != "" {
		token = runID + "." + token
	}
	parts = append(parts, token)
	parts = append(parts, strings.Split(filepath.ToSlash(name), "/")...)
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return "/preview/wt/" + strings.Join(parts, "/")
}
func (s *Server) managedAsset(r *http.Request) (string, string, error) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/preview/wt/"), "/", 6)
	if len(parts) != 6 || s.engine == nil {
		return "", "", store.ErrExecutionSelection
	}
	b, err := s.store.ExecutionBinding(r.Context(), parts[1])
	if err != nil || b.ProjectID != parts[0] || b.ConversationID == "" {
		return "", "", store.ErrExecutionSelection
	}
	runID, digest, scoped := strings.Cut(parts[4], ".")
	if !scoped {
		runID, digest = "", parts[4]
	}
	if !equal(digest, s.previewToken("wt-v1\x00"+b.ConversationID+"\x00"+strings.Join(parts[:4], "\x00")+"\x00"+runID)) {
		return "", "", store.ErrExecutionSelection
	}
	gen, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", "", err
	}
	rev, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return "", "", err
	}
	target, err := s.engine.ResolveViewTarget(r.Context(), b.ProjectID, b.ConversationID, core.ExecutionRef{BindingID: b.ID, Generation: gen, SelectionRevision: rev})
	if err != nil {
		return "", "", err
	}
	if scoped {
		live, err := s.engine.ResolveRunTarget(r.Context(), runID)
		if err != nil || live == nil || *live != *target {
			return "", "", store.ErrExecutionLease
		}
	}
	return target.Root, parts[5], nil
}

// Only sealed turn objects may use the historical repository. Never pass its
// path to Overview, a working-file reader or the live turn fallback.
func (s *Server) sealedManagedTurn(r *http.Request) (*turnReview, error) {
	q := r.URL.Query()
	id := q.Get("task_id")
	if id == "" || s.store == nil || s.engine == nil {
		return nil, nil
	}
	ctx := r.Context()
	ref, err := s.store.TaskExecution(ctx, id)
	if err != nil {
		return nil, store.ErrExecutionTask
	}
	if ref.BindingID == "" {
		return nil, nil
	}
	t, err := s.store.GetTask(ctx, id)
	if err != nil || t == nil || t.ProjectID != q.Get("project_id") || q.Get("conversation_id") != "" && q.Get("conversation_id") != t.ConversationID {
		return nil, store.ErrExecutionTask
	}
	if hasSelector(q) && (q.Get("binding_id") != ref.BindingID || q.Get("generation") != strconv.FormatInt(ref.Generation, 10) || q.Get("selection_revision") != strconv.FormatInt(ref.SelectionRevision, 10)) {
		return nil, store.ErrExecutionTask
	}
	if t.ParentID != "" {
		parent, err := s.store.GetTask(ctx, t.ParentID)
		if err != nil || parent == nil || parent.ProjectID != t.ProjectID || parent.ConversationID != t.ConversationID {
			return nil, store.ErrExecutionTask
		}
		frozen, err := s.store.TaskExecution(ctx, parent.ID)
		if err != nil || frozen != ref {
			return nil, store.ErrExecutionTask
		}
		t = parent
	}
	if !store.Terminal(t.Status) {
		return nil, nil
	}
	review := s.reviewBase(r, *t)
	if review.Baseline != "turn_snapshot" || review.before == "" || review.after == "" {
		return nil, store.ErrExecutionTask
	}
	return &review, nil
}
