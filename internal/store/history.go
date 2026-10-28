package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"botsteam/internal/core"
)

type TaskHistoryEntry struct {
	TaskID     string          `json:"task_id"`
	EmployeeID string          `json:"employee_id"`
	Title      string          `json:"title"`
	Status     core.TaskStatus `json:"status"`
	Summary    string          `json:"summary"`
	UpdatedAt  time.Time       `json:"updated_at"`
	Trust      string          `json:"trust"`
}

// Task outcomes are a separate, project-scoped episodic index. They are not facts
// and are never promoted to validated memory merely because execution settled.
func (s *Store) SearchTaskHistory(ctx context.Context, projectID, currentTaskID, query string) ([]TaskHistoryEntry, error) {
	if projectID == "" || currentTaskID == "" || strings.TrimSpace(query) == "" || len(query) > 1024 {
		return nil, errors.New("project, task and specific query <=1024 bytes required")
	}
	task, err := s.GetTask(ctx, currentTaskID)
	if err != nil {
		return nil, err
	}
	if task == nil || task.ProjectID != projectID {
		return nil, errors.New("task history owner mismatch")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT id,assigned_employee_id,title,status,result_summary,updated_at,conversation_id,channel FROM tasks WHERE project_id=? AND id<>? AND status IN ('completed','failed','cancelled','interrupted')`, projectID, currentTaskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type ranked struct {
		entry TaskHistoryEntry
		score int
		same  bool // same conversation (project chat) or same Bot's direct chat
	}
	candidates := []ranked{}
	for rows.Next() {
		var entry TaskHistoryEntry
		var conversation, channel string
		if err = rows.Scan(&entry.TaskID, &entry.EmployeeID, &entry.Title, &entry.Status, &entry.Summary, &entry.UpdatedAt, &conversation, &channel); err != nil {
			return nil, err
		}
		if memorySecret.MatchString(entry.Title + "\n" + entry.Summary) {
			continue
		}
		score := RelevanceScore(entry.Title, entry.Summary, query)
		if score == 0 {
			continue
		}
		entry.Title, entry.Summary = BoundText(entry.Title, 256), BoundText(entry.Summary, 768)
		entry.Trust = "model_reported_unverified; status is execution state, not test acceptance"
		same := (task.ConversationID != "" && conversation == task.ConversationID) || (task.Channel == core.ChannelDirect && channel == core.ChannelDirect && entry.EmployeeID == task.AssignedEmployeeID)
		candidates = append(candidates, ranked{entry, score, same})
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].same != candidates[j].same {
			return candidates[i].same // equally relevant: the current conversation first
		}
		return candidates[i].entry.UpdatedAt.After(candidates[j].entry.UpdatedAt)
	})
	out, used := []TaskHistoryEntry{}, 2
	for _, c := range candidates {
		b, _ := json.Marshal(c.entry)
		if used+len(b)+1 > 4096 {
			continue
		}
		used += len(b) + 1
		out = append(out, c.entry)
		if len(out) == 5 {
			break
		}
	}
	return out, nil
}
