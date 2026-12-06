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

// CROSS JOIN pins the join order so children are found through ix_tasks_parent
// instead of scanning every task of the project per recursion step.
const usageTree = `WITH RECURSIVE tree(id) AS (SELECT id FROM tasks WHERE id=? UNION SELECT t.id FROM tree p CROSS JOIN tasks t WHERE t.parent_id=p.id AND t.project_id=(SELECT project_id FROM tasks WHERE id=?)) `

// TurnUsage reads one SQLite snapshot. The engine additionally fences live cleanup.
// No total is returned until the root is terminal and every descendant/run settles.
// A stopped, failed or interrupted round is reported too: its tokens were spent.
func (s *Store) TurnUsage(ctx context.Context, id string) (*core.TurnUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return turnUsage(ctx, tx, id, true)
}

// ConversationUsage reports every root round of the conversation that owns root
// task id (the project thread, or that Bot's direct chat) from ONE read snapshot,
// each with the unchanged TurnUsage rules, so the total is the sum of its rounds.
func (s *Store) ConversationUsage(ctx context.Context, id string) (*core.ConversationUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	u := &core.ConversationUsage{TaskID: id, Turns: []core.ConversationTurn{}}
	var parent, channel, employee string
	err = tx.QueryRowContext(ctx, `SELECT project_id,parent_id,channel,conversation_id,assigned_employee_id FROM tasks WHERE id=?`, id).Scan(&u.ProjectID, &parent, &channel, &u.ConversationID, &employee)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUsageTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	if parent != "" {
		return nil, ErrUsageRootRequired
	}
	// Same scope as PriorTurns. A legacy root without a conversation stands alone.
	where, args := `id=?`, []any{id}
	if channel == string(core.ChannelDirect) {
		where, args = `project_id=? AND parent_id='' AND channel='direct' AND assigned_employee_id=?`, []any{u.ProjectID, employee}
	} else if u.ConversationID != "" {
		where, args = `project_id=? AND parent_id='' AND channel='project' AND conversation_id=?`, []any{u.ProjectID, u.ConversationID}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,created_at FROM tasks WHERE `+where+` ORDER BY created_at,id`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		turn := core.ConversationTurn{}
		if err = rows.Scan(&turn.TaskID, &turn.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		u.Turns = append(u.Turns, turn)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range u.Turns {
		turn := &u.Turns[i]
		round, err := turnUsage(ctx, tx, turn.TaskID, false)
		if err != nil {
			return nil, err
		}
		turn.Status, turn.TaskIDs = round.Status, round.TaskIDs
		if !round.Ready {
			continue
		}
		turn.Ready, turn.Complete, turn.Tokens, turn.Bots = true, round.Complete, round.Tokens, len(round.Bots)
		turn.Speed = round.Speed
		turn.KnownRuns, turn.MissingRuns, turn.PartialRuns = round.KnownRuns, round.MissingRuns, round.PartialRuns
	}
	u.Summarize()
	return u, nil
}

func turnUsage(ctx context.Context, tx *sql.Tx, id string, includeDiagnostics bool) (*core.TurnUsage, error) {
	u := &core.TurnUsage{TaskID: id}
	var parent string
	var status core.TaskStatus
	err := tx.QueryRowContext(ctx, `SELECT project_id,parent_id,status,assigned_employee_id FROM tasks WHERE id=?`, id).Scan(&u.ProjectID, &parent, &status, &u.MainEmployeeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUsageTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	if parent != "" {
		return nil, ErrUsageRootRequired
	}
	u.Status = status
	if !Terminal(status) {
		return u, nil
	}
	// An unsettled round still names its tasks so the engine can fence live jobs.
	notReady := func() *core.TurnUsage {
		return &core.TurnUsage{TaskID: id, ProjectID: u.ProjectID, Status: status, TaskIDs: u.TaskIDs}
	}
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
	// The snapshot is looked up per run through ix_events_task_type, newest first: a
	// window over events would scan the whole table for every round.
	query := usageTree + `SELECT r.id,r.task_id,r.employee_id,CASE WHEN r.effective_model<>'' THEN r.effective_model ELSE r.model_id END,r.status,r.finished_at,
	 COALESCE((SELECT e.payload FROM events e WHERE e.task_id=r.task_id AND e.run_id=r.id AND e.type='context_usage' ORDER BY e.id DESC LIMIT 1),''),
	 COALESCE((SELECT e.payload FROM events e WHERE e.task_id=r.task_id AND e.run_id=r.id AND e.type='model_observation' ORDER BY e.id DESC LIMIT 1),'')
	FROM tree CROSS JOIN runs r WHERE r.task_id=tree.id ORDER BY r.started_at,r.rowid`
	rows, err = tx.QueryContext(ctx, query, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := core.TokenUsage{}
	for rows.Next() {
		var runID, taskID, employee, model, runStatus, raw, observation string
		var finished sql.NullTime
		if err = rows.Scan(&runID, &taskID, &employee, &model, &runStatus, &finished, &raw, &observation); err != nil {
			return nil, err
		}
		if !finished.Valid || (runStatus != string(core.RunSettled) && runStatus != string(core.RunFailed) && runStatus != string(core.RunAborted)) {
			return notReady(), nil
		}
		if taskID == id {
			// Only the latest root Run may describe the main chat. A newer
			// missing/partial snapshot clears older occupancy rather than guessing.
			u.MainContext = turnContextSnapshot(raw)
			if includeDiagnostics {
				u.MainRuns = append(u.MainRuns, core.MainRunUsage{RunID: runID, Model: model})
			}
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
		if bot.Speed == nil {
			bot.Speed = &core.ResponseSpeed{}
		}
		speed := runSpeedSnapshot(observation)
		// The final snapshot only checks coverage. Never use its output as the
		// numerator for a different (or partially observed) set of requests.
		speed.Partial = speed.Partial || !known || !final || tokens.Output != speed.OutputTokens || runStatus != string(core.RunSettled)
		addSpeed(bot.Speed, speed)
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
	var speed core.ResponseSpeed
	for _, employee := range order {
		if b := bots[employee]; b.Speed != nil {
			addSpeed(&speed, *b.Speed)
			if b.Speed.MeasuredCalls == 0 {
				b.Speed = nil
			}
		}
		sort.Strings(bots[employee].Models)
		u.Bots = append(u.Bots, *bots[employee])
	}
	if speed.MeasuredCalls > 0 {
		u.Speed = &speed
	}
	u.Ready = true
	u.Complete = u.MissingRuns == 0 && u.PartialRuns == 0
	if u.KnownRuns > 0 || u.MissingRuns == 0 {
		u.Tokens = &total
	}
	if len(u.MainRuns) > 0 {
		if err := readMainRunDiagnostics(ctx, tx, id, u.MainRuns); err != nil {
			return nil, err
		}
	}
	return u, nil
}

// One task-indexed pass, only for the settled single-turn detail. Reports can
// arrive out of order: the earliest available record is not necessarily call 1.
func readMainRunDiagnostics(ctx context.Context, tx *sql.Tx, taskID string, runs []core.MainRunUsage) error {
	byID := make(map[string]*core.MainRunUsage, len(runs))
	for i := range runs {
		byID[runs[i].RunID] = &runs[i]
	}
	// "+id": seek ix_events_task_type and sort the matches rather than walk every event of the task.
	rows, err := tx.QueryContext(ctx, `SELECT run_id,type,payload FROM events WHERE task_id=? AND type IN ('session_context','model_observation') ORDER BY +id`, taskID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var runID, kind string
		var raw []byte
		if err := rows.Scan(&runID, &kind, &raw); err != nil {
			return err
		}
		run := byID[runID]
		if run == nil {
			continue
		}
		switch kind {
		case "session_context":
			var session struct{ Reason string }
			if json.Unmarshal(raw, &session) == nil && session.Reason != "" && session.Reason != "unknown" {
				handover := session.Reason == "main_handover"
				run.MainHandover = &handover
			}
		case "model_observation":
			var obs struct {
				Call    int
				Settled bool
				Tokens  struct{ Input, CacheWrite, CacheRead *int64 }
			}
			if run.FirstRequest == nil && json.Unmarshal(raw, &obs) == nil && obs.Call == 1 && obs.Settled {
				valid := func(n *int64) *int64 {
					if n != nil && *n >= 0 && *n <= 1_000_000_000 {
						return n
					}
					return nil
				}
				run.FirstRequest = &core.RequestInput{Input: valid(obs.Tokens.Input), CacheWrite: valid(obs.Tokens.CacheWrite), CacheRead: valid(obs.Tokens.CacheRead)}
			}
		}
	}
	return rows.Err()
}

func runSpeedSnapshot(raw string) core.ResponseSpeed {
	var record struct {
		Speed core.ResponseSpeed `json:"run_speed"`
	}
	if raw != "" && json.Unmarshal([]byte(raw), &record) == nil {
		s := record.Speed
		calls := int64(s.MeasuredCalls)
		if calls > 0 && calls <= 128 && s.OutputTokens >= calls && s.OutputTokens <= calls*1_000_000_000 && s.DurationMS >= calls && s.DurationMS <= calls*604_800_000 {
			return s
		}
	}
	return core.ResponseSpeed{Partial: true}
}

func addSpeed(sum *core.ResponseSpeed, sample core.ResponseSpeed) {
	sum.OutputTokens += sample.OutputTokens
	sum.DurationMS += sample.DurationMS
	sum.MeasuredCalls += sample.MeasuredCalls
	sum.Partial = sum.Partial || sample.Partial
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
