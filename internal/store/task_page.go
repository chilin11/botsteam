package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"botsteam/internal/core"
)

const (
	maxPageTasks = 2000
	maxPageBytes = 8 << 20
)

var ErrTurnTooLarge = errors.New("a complete turn exceeds the task page budget")

type TaskPageScope struct {
	ProjectID, ConversationID, DirectEmployeeID string
}

type TaskPageOptions struct {
	TailRoots                               int
	BeforeRootID, AfterRootID, AroundTaskID string
}

type TaskPageInfo struct {
	FirstRootID  string `json:"first_root_id"`
	LastRootID   string `json:"last_root_id"`
	AnchorRootID string `json:"anchor_root_id"`
	RootCount    int    `json:"root_count"`
	FirstOrdinal int    `json:"first_ordinal"`
	HasBefore    bool   `json:"has_before"`
	HasAfter     bool   `json:"has_after"`
}

type TaskScopeSummary struct {
	LatestRootID   string   `json:"latest_root_id"`
	TotalRoots     int      `json:"total_roots"`
	HasTeamHistory bool     `json:"has_team_history"`
	ActiveTaskIDs  []string `json:"active_task_ids"`
	CleanupTaskIDs []string `json:"cleanup_task_ids"`
}

type ConversationTaskPage struct {
	Tasks    []core.Task      `json:"tasks"`
	Page     TaskPageInfo     `json:"page"`
	Scope    TaskScopeSummary `json:"scope"`
	roots    []string
	priority map[string]int
}

const taskPageFilter = `t.project_id=?1 AND t.conversation_id=?2 AND t.channel=?3 AND (?4='' OR t.assigned_employee_id=?4)`
const pageRoots = taskPageFilter + ` AND t.parent_id=''`

// Keep cleanup propagation within the same chat even for malformed parent links.
const chatCleanup = `WITH RECURSIVE cleanup(id,parent_id,conversation_id,channel,employee) AS (
 SELECT t.id,t.parent_id,t.conversation_id,t.channel,t.assigned_employee_id FROM remote_executions x JOIN tasks t ON t.id=x.task_id WHERE x.state='unknown' AND t.project_id=?1
 UNION SELECT p.id,p.parent_id,p.conversation_id,p.channel,p.assigned_employee_id FROM cleanup c JOIN tasks p ON p.id=c.parent_id
 WHERE p.project_id=?1 AND p.conversation_id=c.conversation_id AND p.channel=c.channel AND (p.channel!='direct' OR p.assigned_employee_id=c.employee)) `

func (s *Store) taskPageSummary(ctx context.Context, args []any, summary *TaskScopeSummary) error {
	err := s.db.QueryRowContext(ctx, `SELECT count(*),coalesce(max(t.mode!='direct' OR EXISTS(SELECT 1 FROM task_loops l WHERE l.task_id=t.id)),0),
 coalesce((SELECT t.id FROM tasks t WHERE `+pageRoots+` ORDER BY t.created_at DESC,t.id DESC LIMIT 1),'') FROM tasks t WHERE `+pageRoots, args...).Scan(&summary.TotalRoots, &summary.HasTeamHistory, &summary.LatestRootID)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, chatCleanup+`SELECT t.id,t.status IN ('pending','running'),c.id IS NOT NULL FROM tasks t LEFT JOIN cleanup c ON c.id=t.id WHERE `+taskPageFilter+` AND (t.status IN ('pending','running') OR c.id IS NOT NULL) ORDER BY t.created_at,t.id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	summary.ActiveTaskIDs, summary.CleanupTaskIDs = []string{}, []string{}
	for rows.Next() {
		var id string
		var active, cleanup bool
		if err := rows.Scan(&id, &active, &cleanup); err != nil {
			return err
		}
		if active {
			summary.ActiveTaskIDs = append(summary.ActiveTaskIDs, id)
		}
		if cleanup {
			summary.CleanupTaskIDs = append(summary.CleanupTaskIDs, id)
		}
	}
	return rows.Err()
}

func (s *Store) taskPageRoots(ctx context.Context, args []any, opt TaskPageOptions, page *TaskPageInfo) ([]string, error) {
	anchor := cmp.Or(opt.BeforeRootID, opt.AfterRootID, opt.AroundTaskID)
	if anchor != "" {
		query := `SELECT t.id FROM tasks t WHERE ` + pageRoots + ` AND t.id=?5`
		if opt.AroundTaskID != "" {
			query = `WITH RECURSIVE ancestors(id,parent_id) AS (
 SELECT t.id,t.parent_id FROM tasks t WHERE ` + taskPageFilter + ` AND t.id=?5
 UNION SELECT t.id,t.parent_id FROM ancestors a JOIN tasks t ON t.id=a.parent_id WHERE ` + taskPageFilter + `)
 SELECT id FROM ancestors WHERE parent_id=''`
		}
		if err := s.db.QueryRowContext(ctx, query, append(args, anchor)...).Scan(&page.AnchorRootID); err != nil {
			return nil, err
		}
	}
	nearby := func(forward bool, limit int) ([]string, error) {
		query := `SELECT t.id FROM tasks t WHERE ` + pageRoots
		values := args
		if anchor != "" {
			op := "<"
			if forward {
				op = ">"
			}
			query += ` AND (t.created_at,t.id) ` + op + ` (SELECT created_at,id FROM tasks WHERE id=?5)`
			values = append(values, page.AnchorRootID)
		}
		if forward {
			query += ` ORDER BY t.created_at,t.id`
		} else {
			query += ` ORDER BY t.created_at DESC,t.id DESC`
		}
		rows, err := s.db.QueryContext(ctx, query+` LIMIT ?`, append(values, limit)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	}
	if opt.AroundTaskID == "" {
		return nearby(opt.AfterRootID != "", opt.TailRoots)
	}
	// Every prefix is contiguous, centered on the anchor and biased one turn forward on ties.
	left, err := nearby(false, opt.TailRoots-1)
	if err != nil {
		return nil, err
	}
	right, err := nearby(true, opt.TailRoots-1)
	if err != nil {
		return nil, err
	}
	roots := []string{page.AnchorRootID}
	for i := 0; i < len(left) || i < len(right); i++ {
		if i < len(right) {
			roots = append(roots, right[i])
		}
		if i < len(left) {
			roots = append(roots, left[i])
		}
	}
	return roots[:min(len(roots), opt.TailRoots)], nil
}

// SQLite's recursive queue drains one root at a time in navigation order. The
// first excess ID identifies the entire turn to discard, before loading DTOs.
func (s *Store) pageTaskIDs(ctx context.Context, args []any, p *ConversationTaskPage) ([]string, error) {
	data, err := json.Marshal(p.roots)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE tree(rank,id) AS (
 SELECT a.key,t.id FROM json_each(?5) a CROSS JOIN tasks t ON t.id=a.value WHERE `+pageRoots+`
 UNION SELECT tree.rank,t.id FROM tree JOIN tasks t INDEXED BY ix_tasks_parent ON t.parent_id=tree.id WHERE `+taskPageFilter+`
 ORDER BY 1 LIMIT ?6)
 SELECT tree.rank,tree.id,length(CAST(t.description AS BLOB))+length(CAST(t.title AS BLOB))+length(CAST(t.result_summary AS BLOB)) FROM tree JOIN tasks t ON t.id=tree.id ORDER BY tree.rank`, append(args, string(data), maxPageTasks+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	p.priority = make(map[string]int)
	size, start := 0, 0
	for rows.Next() {
		var rank, n int
		var id string
		if err := rows.Scan(&rank, &id, &n); err != nil {
			return nil, err
		}
		if len(ids) > 0 && p.priority[ids[len(ids)-1]] != rank {
			start = len(ids)
		}
		size += n
		if len(ids) == maxPageTasks || size > maxPageBytes {
			if rank == 0 {
				return nil, ErrTurnTooLarge
			}
			p.roots = p.roots[:rank]
			return ids[:start], nil
		}
		p.priority[id] = rank
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (opt TaskPageOptions) Valid(scope TaskPageScope) bool {
	anchors := 0
	for _, id := range []string{opt.BeforeRootID, opt.AfterRootID, opt.AroundTaskID} {
		if id != "" {
			anchors++
		}
	}
	return anchors <= 1 && opt.TailRoots >= 1 && opt.TailRoots <= 100 && scope.ProjectID != "" && (scope.DirectEmployeeID == "" || scope.ConversationID == "")
}

func (s *Store) ListConversationTaskPage(ctx context.Context, scope TaskPageScope, opt TaskPageOptions) (*ConversationTaskPage, error) {
	if !opt.Valid(scope) {
		return nil, errors.New("invalid task page")
	}
	p, err := s.readTaskPage(ctx, scope, opt)
	if err != nil {
		return nil, err
	}
	if err = p.FitBudget(); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) readTaskPage(ctx context.Context, scope TaskPageScope, opt TaskPageOptions) (*ConversationTaskPage, error) {
	channel := core.ChannelProject
	if scope.DirectEmployeeID != "" {
		channel = core.ChannelDirect
	}
	args := []any{scope.ProjectID, scope.ConversationID, channel, scope.DirectEmployeeID}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := &ConversationTaskPage{Tasks: []core.Task{}}
	roots, err := s.taskPageRoots(ctx, args, opt, &p.Page)
	if err != nil {
		return nil, err
	}
	if err = s.taskPageSummary(ctx, args, &p.Scope); err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		p.Page.HasBefore = opt.AfterRootID != ""
		p.Page.HasAfter = opt.BeforeRootID != ""
		return p, nil
	}
	p.roots = roots
	ids, err := s.pageTaskIDs(ctx, args, p)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	p.Tasks, err = s.listTasksLocked(ctx, `id IN (SELECT value FROM json_each(?))`, string(data))
	if err != nil {
		return nil, err
	}
	if len(p.Tasks) != len(ids) {
		return nil, errors.New("incomplete task page")
	}
	for _, task := range p.Tasks {
		if task.ParentID == "" {
			p.Page.FirstRootID = task.ID
			break
		}
	}
	err = s.db.QueryRowContext(ctx, `SELECT count(*)+1 FROM tasks t WHERE `+pageRoots+` AND (t.created_at,t.id)<(SELECT created_at,id FROM tasks WHERE id=?5)`, append(args, p.Page.FirstRootID)...).Scan(&p.Page.FirstOrdinal)
	if err != nil {
		return nil, err
	}
	return p, nil
}

// FitBudget is also applied after runtime overlays, including the JSON encoder's newline.
func (p *ConversationTaskPage) FitBudget() error {
	sizes := make([]int, len(p.roots))
	total := 0
	var ordered []string
	for i := range p.Tasks {
		if p.Tasks[i].ParentID == "" {
			ordered = append(ordered, p.Tasks[i].ID)
		}
		data, err := json.Marshal(&p.Tasks[i])
		if err != nil {
			return err
		}
		rank, ok := p.priority[p.Tasks[i].ID]
		if !ok || rank >= len(sizes) {
			return errors.New("invalid task page rank")
		}
		sizes[rank] += len(data) + 1
		total += len(data) + 1
	}
	if len(ordered) != len(p.roots) {
		return errors.New("incomplete task page")
	}
	for {
		if len(ordered) > 0 {
			p.Page.FirstRootID, p.Page.LastRootID = ordered[0], ordered[len(ordered)-1]
			p.Page.RootCount = len(ordered)
			p.Page.HasBefore = p.Page.FirstOrdinal > 1
			p.Page.HasAfter = p.Page.FirstOrdinal+len(ordered)-1 < p.Scope.TotalRoots
		}
		header := *p
		header.Tasks = []core.Task{}
		data, err := json.Marshal(header)
		if err != nil {
			return err
		}
		// The last task's extra comma accounts for the encoder's newline.
		if len(data)+max(1, total) <= maxPageBytes {
			p.Tasks = slices.DeleteFunc(p.Tasks, func(t core.Task) bool { return p.priority[t.ID] >= len(ordered) })
			p.roots = p.roots[:len(ordered)]
			return nil
		}
		if len(ordered) <= 1 {
			return ErrTurnTooLarge
		}
		last := len(ordered) - 1
		total -= sizes[last]
		if p.priority[ordered[0]] == last {
			ordered = ordered[1:]
			p.Page.FirstOrdinal++
		} else {
			ordered = ordered[:last]
		}
	}
}
