package store

import (
	"context"
	"encoding/json"
	"errors"
)

type RecentStatus struct {
	RecentConversation
	Status          string `json:"status"`
	TaskID          string `json:"task_id"`
	LoopID          string `json:"loop_id,omitempty"`
	AttentionType   string `json:"attention_type,omitempty"`
	AttentionID     string `json:"attention_id,omitempty"`
	AttentionTaskID string `json:"attention_task_id,omitempty"`
	AttentionRunID  string `json:"attention_run_id,omitempty"`
	NotificationID  string `json:"notification_id,omitempty"`
}

func (s *Store) RecentWithStatus(ctx context.Context) ([]RecentStatus, error) {
	return s.RecentWithSidebar(ctx, "")
}
func (s *Store) RecentWithSidebar(ctx context.Context, projectID string) ([]RecentStatus, error) {
	return s.recentStatuses(ctx, 50, projectID)
}

// Live permissions, questions, credentials and Loop waits are overlaid in the API
// before filtering; no activity cutoff may hide a candidate here.
func (s *Store) ActionableCandidates(ctx context.Context) ([]RecentStatus, error) {
	return s.recentStatuses(ctx, -1, "")
}

func (s *Store) recentStatuses(ctx context.Context, limit int, sidebar string) ([]RecentStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := s.recentConversationsLocked(ctx, true, limit, sidebar)
	if err != nil {
		return nil, err
	}
	out := make([]RecentStatus, len(list))
	for i, r := range list {
		out[i] = RecentStatus{RecentConversation: r, Status: "idle"}
	}
	if len(list) == 0 {
		return out, nil
	}
	data, err := json.Marshal(list)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `WITH ranked AS (
 SELECT a.key AS idx,t.id,t.status,ROW_NUMBER() OVER(PARTITION BY a.key ORDER BY t.status IN ('pending','running') DESC,t.created_at DESC,t.id DESC) AS pos,
 max(t.status IN ('pending','running') OR EXISTS(SELECT 1 FROM tasks d WHERE (d.id=t.id OR d.parent_id=t.id) AND (d.status IN ('pending','running') OR EXISTS(SELECT 1 FROM command_jobs j WHERE j.task_id=d.id AND j.state IN ('foreground','background'))))) OVER(PARTITION BY a.key) AS running,
 coalesce((SELECT id FROM loop_jobs WHERE conversation_id=t.conversation_id),'') AS loop_id
 FROM json_each(?) a CROSS JOIN tasks t INDEXED BY ix_tasks_root_page ON t.project_id=json_extract(a.value,'$.project_id') AND t.channel=json_extract(a.value,'$.channel') AND t.conversation_id=json_extract(a.value,'$.conversation_id')
 WHERE t.parent_id='' AND (t.channel='project' OR t.assigned_employee_id=json_extract(a.value,'$.employee_id')))
 SELECT idx,id,status,running,loop_id
 FROM ranked r WHERE pos=1`, string(data))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var id, status, loopID string
		var running bool
		if err := rows.Scan(&i, &id, &status, &running, &loopID); err != nil {
			return nil, err
		}
		row := &out[i]
		row.TaskID = id
		row.LoopID = loopID
		switch {
		case running:
			row.Status = "running"
		case status == "failed" || status == "interrupted":
			row.Status = "failed"
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, r := range out {
		if r.TaskID == "" {
			return nil, errors.New("recent scope changed")
		}
	}
	return out, nil
}
