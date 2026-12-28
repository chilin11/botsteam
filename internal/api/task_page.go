package api

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func taskListQuery(raw string) (url.Values, bool) {
	query, err := url.ParseQuery(raw)
	// ParseQuery drops malformed values. A broken page request must not become an unbounded legacy read.
	if err != nil {
		for part := range strings.SplitSeq(raw, "&") {
			key, _, _ := strings.Cut(part, "=")
			name, _ := url.QueryUnescape(key)
			switch name {
			case "tail_roots", "before_root_id", "after_root_id", "around_task_id", "direct_employee_id":
				return nil, true
			}
		}
	}
	return query, query.Has("tail_roots") || query.Has("before_root_id") || query.Has("after_root_id") || query.Has("around_task_id") || query.Has("direct_employee_id")
}

func parseTaskPage(q url.Values, project string) (store.TaskPageScope, store.TaskPageOptions, bool) {
	scope := store.TaskPageScope{ProjectID: project, ConversationID: q.Get("conversation_id"), DirectEmployeeID: q.Get("direct_employee_id")}
	count, err := strconv.ParseUint(q.Get("tail_roots"), 10, 8)
	opt := store.TaskPageOptions{TailRoots: int(count), BeforeRootID: q.Get("before_root_id"), AfterRootID: q.Get("after_root_id"), AroundTaskID: q.Get("around_task_id")}
	if err != nil || !q.Has("conversation_id") || !opt.Valid(scope) {
		return scope, opt, false
	}
	for _, key := range []string{"project_id", "conversation_id", "direct_employee_id", "tail_roots", "before_root_id", "after_root_id", "around_task_id"} {
		if len(q[key]) > 1 || q.Has(key) && key != "conversation_id" && key != "project_id" && strings.TrimSpace(q.Get(key)) == "" {
			return scope, opt, false
		}
	}
	return scope, opt, true
}

func (s *Server) handleTaskPage(w http.ResponseWriter, r *http.Request, project string, query url.Values) {
	scope, opt, ok := parseTaskPage(query, project)
	if !ok {
		writeError(w, 400, "invalid task page parameters")
		return
	}
	data, err := s.store.EncodeConversationTaskPage(r.Context(), scope, opt, func(tasks []core.Task, states, cleanup map[string]string) {
		s.applyTaskViews(project, tasks, states, cleanup)
	})
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "task anchor not found")
		return
	}
	if errors.Is(err, store.ErrTurnTooLarge) {
		writeJSON(w, 422, map[string]string{"code": "turn_too_large", "error": err.Error()})
		return
	}
	if err != nil {
		writeError(w, 500, "could not read task page")
		return
	}
	writeNegotiatedJSON(w, r, 200, encodedJSON(data))
}
