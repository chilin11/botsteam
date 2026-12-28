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
	return s.statusesLocked(ctx, list)
}

const liveRoots = `WITH live(id) AS (
 SELECT id FROM tasks WHERE status IN ('pending','running')
 UNION SELECT task_id FROM command_jobs WHERE state IN ('foreground','background')
), live_roots AS (
 SELECT r.project_id,r.channel,r.conversation_id,
 CASE WHEN r.channel='direct' THEN r.assigned_employee_id ELSE '' END AS employee_id,
 r.id,r.created_at,r.status IN ('pending','running') AS root_live
 FROM live a CROSS JOIN tasks d ON d.id=a.id
 CROSS JOIN tasks r ON r.id=coalesce(nullif(d.parent_id,''),d.id)
 WHERE r.parent_id=''
)`

// RunningCandidates maps live tasks and commands back to navigable roots before
// computing activity. A settled root may still own a live member or command.
func (s *Store) RunningCandidates(ctx context.Context) ([]RecentStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, liveRoots+`, scopes AS (
 SELECT DISTINCT project_id,channel,conversation_id,employee_id FROM live_roots
), recent AS (
 SELECT a.project_id,a.channel,c.id AS conversation_id,coalesce(f.employee_id,'') AS employee_id,c.title,
 (SELECT max(`+taskActivity+`) FROM tasks t WHERE t.conversation_id=c.id AND t.project_id=a.project_id AND t.channel='project') AS activity
 FROM scopes a JOIN conversations c ON c.id=a.conversation_id AND c.project_id=a.project_id
 LEFT JOIN conversation_forks f ON f.conversation_id=c.id
 WHERE a.channel='project' AND c.archived=0 AND (a.project_id NOT GLOB 'direct_*' OR f.conversation_id IS NOT NULL)
 AND NOT EXISTS (SELECT 1 FROM loop_jobs j WHERE j.conversation_id=c.id AND j.current_task_id='' AND j.attention_task_id='')
 UNION ALL
 SELECT a.project_id,a.channel,'',e.id,e.name,max(`+taskActivity+`)
 FROM scopes a JOIN employees e ON e.id=a.employee_id
 CROSS JOIN tasks t INDEXED BY ix_tasks_direct_activity ON t.project_id=a.project_id AND t.conversation_id='' AND t.channel='direct'
 WHERE a.channel='direct' AND a.conversation_id='' AND t.parent_id='' AND t.assigned_employee_id=e.id AND t.mode='direct'
 GROUP BY a.project_id,e.id
)
 SELECT p.id,p.name,r.conversation_id,r.employee_id,r.title,r.channel,r.activity
 FROM recent r JOIN projects p ON p.id=r.project_id
 WHERE p.id NOT GLOB 'direct_*' OR p.default_employee_id=r.employee_id
 ORDER BY r.activity DESC,p.id,r.channel,r.conversation_id,r.employee_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []RecentConversation
	for rows.Next() {
		var r RecentConversation
		var activity string
		if err := rows.Scan(&r.ProjectID, &r.ProjectName, &r.ConversationID, &r.EmployeeID, &r.Title, &r.Channel, &activity); err != nil {
			return nil, err
		}
		var ok bool
		if r.ActivityAt, ok = storedTime(activity); !ok {
			return nil, errors.New("invalid stored conversation activity time")
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.statusesLocked(ctx, list)
}

func (s *Store) statusesLocked(ctx context.Context, list []RecentConversation) ([]RecentStatus, error) {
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
	rows, err := s.db.QueryContext(ctx, liveRoots+`, ranked AS (
 SELECT *,row_number() OVER(PARTITION BY project_id,channel,conversation_id,employee_id ORDER BY root_live DESC,created_at DESC,id DESC) pos
 FROM live_roots
), chats AS MATERIALIZED (
 SELECT key AS idx,json_extract(value,'$.project_id') project,json_extract(value,'$.conversation_id') conv,
 json_extract(value,'$.channel') channel,json_extract(value,'$.employee_id') employee FROM json_each(?)
)
 SELECT a.idx,t.id,t.status,r.id IS NOT NULL,coalesce((SELECT id FROM loop_jobs WHERE conversation_id=a.conv),'')
 FROM chats a LEFT JOIN ranked r ON r.project_id=a.project AND r.conversation_id=a.conv AND r.channel=a.channel
 AND r.employee_id=CASE WHEN a.channel='direct' THEN a.employee ELSE '' END AND r.pos=1
 CROSS JOIN tasks t ON t.id=coalesce(CASE WHEN r.root_live THEN r.id END,
 (SELECT x.id FROM tasks x INDEXED BY ix_tasks_root_page WHERE x.project_id=a.project AND x.conversation_id=a.conv AND x.channel=a.channel
 AND x.parent_id='' AND (a.channel='project' OR x.assigned_employee_id=a.employee) ORDER BY x.created_at DESC,x.id DESC LIMIT 1))`, string(data))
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
