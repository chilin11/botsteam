package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"botsteam/internal/core"
)

// DependencyStates deliberately omits prompts, result bodies, attachments and handoffs.
// The result follows declaration order, including when a later dependency fails first.
func (s *Store) DependencyStates(ctx context.Context, t *core.Task) ([]*core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return dependencyStates(ctx, s.db, t)
}

func dependencyStates(ctx context.Context, q rowsQuerier, t *core.Task) ([]*core.Task, error) {
	ids := t.DependencyTaskIDs
	if len(ids) == 0 {
		return nil, nil
	}
	channel := t.Channel
	if channel == "" {
		channel = core.ChannelProject
	}
	byID := make(map[string]*core.Task, len(ids))
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := []any{t.ParentID, t.ProjectID, t.ConversationID, channel}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := q.QueryContext(ctx, `SELECT d.id,d.project_id,d.parent_id,d.conversation_id,d.channel,d.title,d.assigned_employee_id,d.status,
 coalesce(c.revision,0),coalesce(c.user_interrupted,0),coalesce(c.dispatch_paused,0),coalesce(c.blocked_by,''),p.created_at,r.created_at
 FROM tasks d JOIN tasks p ON p.id=? AND p.project_id=? AND p.conversation_id=? AND p.channel=? AND p.parent_id=''
 JOIN tasks r ON r.id=CASE WHEN d.parent_id='' THEN d.id ELSE d.parent_id END AND r.parent_id=''
 LEFT JOIN task_controls c ON c.task_id=d.id
 WHERE d.id IN (?`+strings.Repeat(",?", len(chunk)-1)+`) AND d.project_id=p.project_id AND d.channel=p.channel AND d.conversation_id=p.conversation_id
 AND r.project_id=p.project_id AND r.channel=p.channel AND r.conversation_id=p.conversation_id
 AND (d.parent_id=p.id OR (p.conversation_id<>'' AND r.id<>p.id AND d.status='completed' AND r.status='completed'))`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var d core.Task
			var c core.TaskControl
			var current, owner time.Time
			if err := rows.Scan(&d.ID, &d.ProjectID, &d.ParentID, &d.ConversationID, &d.Channel, &d.Title, &d.AssignedEmployeeID, &d.Status, &c.Revision, &c.UserInterrupted, &c.DispatchPaused, &c.BlockedBy, &current, &owner); err != nil {
				rows.Close()
				return nil, err
			}
			if d.ParentID != t.ParentID && !owner.Before(current) {
				continue
			}
			c.TaskID = d.ID
			d.Control = &c
			byID[d.ID] = &d
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]*core.Task, 0, len(ids))
	for _, id := range ids {
		if byID[id] == nil || id == t.ID {
			return nil, errors.New("dependency owner mismatch or missing")
		}
		out = append(out, byID[id])
		delete(byID, id)
	}
	return out, nil
}

// Recheck ownership and completion under the same read lock as the handoffs
// and terminal events. Never rely on eligibility cached before a slot wait.
func (s *Store) DependencyDeliveries(ctx context.Context, t *core.Task, includeReplies bool) ([]*core.Task, map[string]TaskFinalReply, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	deps, err := dependencyStates(ctx, s.db, t)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range deps {
		if d.Status != core.TaskCompleted {
			return nil, nil, fmt.Errorf("dependency %s is not a completed sibling", d.ID)
		}
	}
	ids := t.DependencyTaskIDs
	handoffs, err := s.taskHandoffs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range deps {
		d.Handoff = handoffs[d.ID]
	}
	if !includeReplies {
		return deps, nil, nil
	}
	replies := make(map[string]TaskFinalReply, len(ids))
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx, `SELECT e.task_id,e.id,e.run_id,e.payload,
 (SELECT CASE WHEN instr(v.payload,'"cited_reads":')>0 THEN v.payload END FROM events v
  WHERE v.task_id=e.task_id AND v.type='delivery_version' AND v.run_id=e.run_id AND v.id<e.id ORDER BY v.id DESC LIMIT 1)
 FROM events e JOIN
 (SELECT task_id,max(id) AS latest FROM events WHERE task_id IN (?`+strings.Repeat(",?", len(chunk)-1)+`) AND type IN ('task_completed','task_failed','task_cancelled','task_interrupted') GROUP BY task_id) last ON e.id=last.latest WHERE e.type='task_completed'`, args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id string
			var r TaskFinalReply
			var raw, version []byte
			var data struct {
				Reply string `json:"reply"`
			}
			if err := rows.Scan(&id, &r.EventID, &r.RunID, &raw, &version); err != nil {
				rows.Close()
				return nil, nil, err
			}
			if err := json.Unmarshal(raw, &data); err != nil {
				rows.Close()
				return nil, nil, err
			}
			r.Text = data.Reply
			if h := handoffs[id]; h != nil && h.Revision > 0 && r.RunID != "" && len(version) > 0 && len(version) <= 64<<10 {
				var v DeliveryVersion
				if json.Unmarshal(version, &v) == nil && v.HandoffRevision == h.Revision && len(v.CitedReads) > 0 {
					r.ReadSource = &v
				}
			}
			replies[id] = r
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return deps, replies, nil
}

// ResumeChildren reads only the version, affected paths and control state for
// acknowledged deliveries. Failed work still needs its brief for takeover.
func (s *Store) ResumeChildren(ctx context.Context, parentID string, cursor map[string]string) ([]core.Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(cursor) > 32 {
		cursor = nil
	}
	seen, err := json.Marshal(cursor)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,t.assigned_employee_id,t.status,t.title,t.kind,t.read_only,t.updated_at,
 CASE WHEN seen.key IS NOT NULL AND t.status='completed' AND t.kind='' THEN '' ELSE t.result_summary END,
 CASE WHEN t.status='failed' THEN t.description ELSE '' END,t.dependency_ids_json,
 coalesce(c.revision,0),coalesce(c.user_interrupted,0),coalesce(c.dispatch_paused,0),coalesce(c.reason,''),coalesce(c.blocked_by,''),coalesce(c.retry_of,''),coalesce(c.replacement_task_id,''),
 coalesce(h.revision,0),h.created_at,coalesce(h.changed_files_json,'[]'),coalesce(h.unresolved_issues,''),
 CASE WHEN seen.key IS NULL THEN coalesce(h.test_evidence,'') ELSE '' END
 FROM tasks t LEFT JOIN task_controls c ON c.task_id=t.id LEFT JOIN handoffs h ON h.task_id=t.id
 LEFT JOIN json_each(?) seen ON seen.key=t.id AND h.revision>0 AND seen.value=t.status||':'||h.revision
 WHERE t.parent_id=? ORDER BY t.created_at,t.id`, string(seen), parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var children []core.Task
	for rows.Next() {
		var t core.Task
		var c core.TaskControl
		var deps, files string
		var h core.HandoffContract
		var created *time.Time
		if err := rows.Scan(&t.ID, &t.AssignedEmployeeID, &t.Status, &t.Title, &t.Kind, &t.ReadOnly, &t.UpdatedAt, &t.ResultSummary, &t.Description, &deps,
			&c.Revision, &c.UserInterrupted, &c.DispatchPaused, &c.Reason, &c.BlockedBy, &c.RetryOf, &c.ReplacementID,
			&h.Revision, &created, &files, &h.UnresolvedIssues, &h.TestEvidence); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(deps), &t.DependencyTaskIDs); err != nil {
			return nil, err
		}
		c.TaskID = t.ID
		t.Control = &c
		t.ParentID = parentID
		if Terminal(t.Status) && created != nil {
			h.CreatedAt = *created
			h.SourceTaskID = t.ID
			h.SourceEmployeeID = t.AssignedEmployeeID
			if err := json.Unmarshal([]byte(files), &h.ChangedFiles); err != nil {
				return nil, err
			}
			t.Handoff = &h
		}
		children = append(children, t)
	}
	return children, rows.Err()
}

type ChildState struct {
	ID     string
	Status core.TaskStatus
}

// ChildStates omits task bodies, handoffs and attachments from the wait predicate.
func (s *Store) ChildStates(ctx context.Context, parentID string) ([]ChildState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,status FROM tasks WHERE parent_id=?`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChildState
	for rows.Next() {
		var child ChildState
		if err := rows.Scan(&child.ID, &child.Status); err != nil {
			return nil, err
		}
		out = append(out, child)
	}
	return out, rows.Err()
}
