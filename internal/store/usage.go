package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"

	"botsteam/internal/core"
)

var ErrUsageTaskNotFound = errors.New("task not found")
var ErrUsageRootRequired = errors.New("usage requires a root task")

const usageTree = `WITH RECURSIVE tree(id) AS (SELECT id FROM tasks WHERE id=? UNION SELECT t.id FROM tasks t JOIN tree p ON t.parent_id=p.id WHERE t.project_id=(SELECT project_id FROM tasks WHERE id=?)) `

// TurnUsage reads one SQLite snapshot. The engine additionally fences live cleanup.
// No total is returned until the root completes and every descendant/run settles.
func (s *Store) TurnUsage(ctx context.Context, id string) (*core.TurnUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	u := &core.TurnUsage{TaskID: id}
	var parent string
	var status core.TaskStatus
	err = tx.QueryRowContext(ctx, `SELECT project_id,parent_id,status,assigned_employee_id FROM tasks WHERE id=?`, id).Scan(&u.ProjectID, &parent, &status, &u.MainEmployeeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUsageTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	if parent != "" {
		return nil, ErrUsageRootRequired
	}
	if status != core.TaskCompleted {
		return u, nil
	}
	notReady := func() *core.TurnUsage { return &core.TurnUsage{TaskID: id, ProjectID: u.ProjectID} }
	rows, err := tx.QueryContext(ctx, usageTree+`SELECT t.id,t.assigned_employee_id,t.status FROM tasks t JOIN tree ON tree.id=t.id ORDER BY t.created_at,t.id`, id, id)
	if err != nil {
		return nil, err
	}
	bots := map[string]*core.BotUsage{}
	order := []string{}
	botFor := func(employee string) *core.BotUsage {
		if bots[employee] == nil {
			bots[employee] = &core.BotUsage{EmployeeID: employee, Models: []string{}}
			order = append(order, employee)
		}
		return bots[employee]
	}
	for rows.Next() {
		var task, employee string
		var state core.TaskStatus
		if err = rows.Scan(&task, &employee, &state); err != nil {
			rows.Close()
			return nil, err
		}
		if !Terminal(state) {
			rows.Close()
			return notReady(), nil
		}
		u.TaskIDs = append(u.TaskIDs, task)
		botFor(employee).Tasks++
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	// Each run contributes its LAST snapshot only. Event task/run identity must
	// agree; legacy cumulative session snapshots have no reliable run scope.
	query := usageTree + `, latest AS (
	 SELECT e.run_id,e.payload,ROW_NUMBER() OVER (PARTITION BY e.run_id ORDER BY e.id DESC) AS n
	 FROM events e JOIN runs r ON r.id=e.run_id AND r.task_id=e.task_id JOIN tree ON tree.id=r.task_id WHERE e.type='context_usage'
) SELECT r.task_id,r.employee_id,CASE WHEN r.effective_model<>'' THEN r.effective_model ELSE r.model_id END,r.status,r.finished_at,COALESCE(l.payload,'')
	FROM runs r JOIN tree ON tree.id=r.task_id LEFT JOIN latest l ON l.run_id=r.id AND l.n=1 ORDER BY r.started_at,r.rowid`
	rows, err = tx.QueryContext(ctx, query, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := core.TokenUsage{}
	for rows.Next() {
		var taskID, employee, model, runStatus, raw string
		var finished sql.NullTime
		if err = rows.Scan(&taskID, &employee, &model, &runStatus, &finished, &raw); err != nil {
			return nil, err
		}
		if !finished.Valid || (runStatus != string(core.RunSettled) && runStatus != string(core.RunFailed) && runStatus != string(core.RunAborted)) {
			return notReady(), nil
		}
		if taskID == id {
			// Only the latest root Run may describe the main chat. A newer
			// missing/partial snapshot clears older occupancy rather than guessing.
			u.MainContext = turnContextSnapshot(raw)
		}
		bot := botFor(employee)
		bot.Runs++
		if model != "" {
			found := false
			for _, m := range bot.Models {
				if m == model {
					found = true
					break
				}
			}
			if !found {
				bot.Models = append(bot.Models, model)
			}
		}
		tokens, final, known := usageSnapshot(raw)
		if !known {
			bot.MissingRuns++
			u.MissingRuns++
			continue
		}
		bot.KnownRuns++
		u.KnownRuns++
		if !final {
			bot.PartialRuns++
			u.PartialRuns++
		}
		addUsage(&bot.Tokens, tokens)
		addUsage(&total, tokens)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, employee := range order {
		sort.Strings(bots[employee].Models)
		u.Bots = append(u.Bots, *bots[employee])
	}
	u.Ready = true
	u.Complete = u.MissingRuns == 0 && u.PartialRuns == 0
	if u.KnownRuns > 0 || u.MissingRuns == 0 {
		u.Tokens = &total
	}
	return u, nil
}

func usageSnapshot(raw string) (core.TokenUsage, bool, bool) {
	var snapshot struct {
		Scope  string `json:"usage_scope"`
		Final  bool   `json:"usage_final"`
		Tokens *struct {
			Input  *int64 `json:"input"`
			Output *int64 `json:"output"`
			Read   *int64 `json:"cacheRead"`
			Write  *int64 `json:"cacheWrite"`
		} `json:"tokens"`
	}
	if json.Unmarshal([]byte(raw), &snapshot) != nil || snapshot.Scope != "run" || snapshot.Tokens == nil {
		return core.TokenUsage{}, false, false
	}
	t := snapshot.Tokens
	for _, value := range []*int64{t.Input, t.Output, t.Read, t.Write} {
		if value == nil || *value < 0 || *value > 1e12 {
			return core.TokenUsage{}, false, false
		}
	}
	u := core.TokenUsage{Input: *t.Input, Output: *t.Output, CacheRead: *t.Read, CacheWrite: *t.Write}
	u.Total = u.Input + u.Output + u.CacheRead + u.CacheWrite
	return u, snapshot.Final, true
}

func addUsage(a *core.TokenUsage, b core.TokenUsage) {
	a.Input += b.Input
	a.Output += b.Output
	a.CacheRead += b.CacheRead
	a.CacheWrite += b.CacheWrite
	a.Total += b.Total
}

func turnContextSnapshot(raw string) *core.TurnContext {
	var snapshot struct {
		Final   bool              `json:"usage_final"`
		Context *core.TurnContext `json:"contextUsage"`
	}
	if json.Unmarshal([]byte(raw), &snapshot) != nil || !snapshot.Final || snapshot.Context == nil {
		return nil
	}
	c := snapshot.Context
	if (c.Tokens != nil && (*c.Tokens < 0 || *c.Tokens > 1e12)) || (c.ContextWindow != nil && (*c.ContextWindow <= 0 || *c.ContextWindow > 1e12)) {
		return nil
	}
	return c
}
