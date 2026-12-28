package api

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"net/http"
	"strings"
)

func (s *Server) handleRecentStatus(w http.ResponseWriter, r *http.Request) {
	actionable := r.URL.Query().Get("actionable") == "1"
	running := r.URL.Query().Get("running") == "1"
	var rows []store.RecentStatus
	var err error
	switch {
	case actionable:
		rows, err = s.store.ActionableCandidates(r.Context())
	case running:
		rows, err = s.store.RunningCandidates(r.Context())
	default:
		rows, err = s.store.RecentWithSidebar(r.Context(), r.URL.Query().Get("sidebar_project_id"))
	}
	if err != nil {
		writeNotificationUnavailable(w)
		return
	}
	if len(rows) > 0 && s.services.Permissions != nil {
		pending, _, err := s.pendingNotificationActions(r.Context())
		if err != nil {
			writeNotificationUnavailable(w)
			return
		}
		type chatKey struct{ project, conversation, employee string }
		byChat := make(map[chatKey]notificationAction, len(pending))
		for _, p := range pending {
			key := chatKey{project: p.ProjectID, conversation: p.ConversationID}
			if p.ConversationID == "" {
				key.employee = p.EmployeeID
			}
			if _, ok := byChat[key]; !ok {
				byChat[key] = p
			}
		}
		for i := range rows {
			row := &rows[i]
			key := chatKey{project: row.ProjectID, conversation: row.ConversationID}
			if row.Channel == core.ChannelDirect {
				key.employee = row.EmployeeID
			}
			p, ok := byChat[key]
			if !ok {
				continue
			}
			row.Status = "needs_attention"
			row.AttentionType = strings.TrimSuffix(p.Kind, "_pending")
			row.AttentionID = p.SourceID
			row.AttentionTaskID = p.TaskID
			row.AttentionRunID = p.RunID
			row.NotificationID = p.ID
			if p.LoopID != "" {
				row.LoopID = p.LoopID
			}
		}
	}
	if actionable || running {
		status := "running"
		if actionable {
			status = "needs_attention"
		}
		filtered := rows[:0]
		for _, row := range rows {
			if row.Status == status {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	writeNegotiatedJSON(w, r, 200, rows)
}
