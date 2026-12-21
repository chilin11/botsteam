package api

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"net/http"
	"strings"
)

func (s *Server) handleRecentStatus(w http.ResponseWriter, r *http.Request) {
	actionable := r.URL.Query().Get("actionable") == "1"
	var rows []store.RecentStatus
	var err error
	if actionable {
		rows, err = s.store.ActionableCandidates(r.Context())
	} else {
		rows, err = s.store.RecentWithSidebar(r.Context(), r.URL.Query().Get("sidebar_project_id"))
	}
	if err != nil {
		writeNotificationUnavailable(w)
		return
	}
	if s.services.Permissions != nil {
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
	if actionable {
		// Preserve the existing activity order within each urgency tier.
		filtered := make([]store.RecentStatus, 0)
		for _, status := range []string{"needs_attention"} {
			for _, row := range rows {
				if row.Status == status {
					filtered = append(filtered, row)
				}
			}
		}
		rows = filtered
	}
	writeJSON(w, 200, rows)
}
