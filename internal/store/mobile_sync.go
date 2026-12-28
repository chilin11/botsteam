package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"botsteam/internal/core"
)

type MobileSyncOptions struct {
	TaskPageOptions
	RefreshRootIDs []string
	HistoryEpoch   string
	Pending        map[string][]string
}

type MobileRoot struct {
	RootID  string   `json:"root_id"`
	Ordinal int      `json:"ordinal"`
	Reasons []string `json:"reasons"`
}

type MobileWindowError struct{ Roots []MobileRoot }

func (*MobileWindowError) Error() string { return "required turns exceed mobile window budget" }

type MobileSnapshot struct {
	MobileHistory
	ThroughEventID int64
	Page           TaskPageInfo
	Scope          TaskScopeSummary
	// Window is in navigation priority order; each prefix remains contiguous.
	Window         []string
	Roots          map[string]MobileRoot
	Required       []MobileRoot
	Tasks          []core.Task
	RootByTask     map[string]string
	Plans, Cleanup map[string]string
	Events         map[string][]core.Event
	Gaps           map[string][]MobileGap
}

func (s *Store) ReadMobileSync(ctx context.Context, m MobileScope, opt MobileSyncOptions) (*MobileSnapshot, error) {
	if opt.TailRoots == 0 {
		opt.TailRoots = 20
	}
	if !opt.Valid(TaskPageScope{ProjectID: m.ProjectID, ConversationID: m.ConversationID, DirectEmployeeID: m.DirectEmployeeID}) || len(opt.RefreshRootIDs) > 32 {
		return nil, errors.New("invalid mobile options")
	}
	snap := &MobileSnapshot{Roots: map[string]MobileRoot{}, RootByTask: map[string]string{}, Plans: map[string]string{}, Events: map[string][]core.Event{}, Gaps: map[string][]MobileGap{}}
	err := s.mobileRead(ctx, m, opt.HistoryEpoch, func(tx *sql.Tx, h MobileHistory) error {
		snap.MobileHistory = h
		var err error
		snap.ThroughEventID, err = mobileHigh(ctx, tx, m.ProjectID)
		if err != nil {
			return err
		}
		reader := taskReader{tx}
		args := m.args()
		p := &ConversationTaskPage{}
		snap.Window, err = reader.taskPageRoots(ctx, args, opt.TaskPageOptions, &snap.Page)
		if err != nil {
			return err
		}
		if err = reader.taskPageSummary(ctx, args, p); err != nil {
			return err
		}
		snap.Scope = p.Scope
		snap.Cleanup = p.cleanup
		if len(snap.Window) == 0 {
			snap.Page.HasBefore = opt.AfterRootID != ""
			snap.Page.HasAfter = opt.BeforeRootID != ""
		}
		if err = snap.selectRoots(ctx, tx, args, opt); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, root := range snap.Required {
			p.roots = append(p.roots, root.RootID)
			seen[root.RootID] = true
		}
		for _, id := range snap.Window {
			if !seen[id] {
				p.roots = append(p.roots, id)
			}
		}
		if len(p.roots) == 0 {
			return nil
		}
		ids, err := reader.pageTaskIDs(ctx, args, p)
		if err != nil {
			return err
		}
		if len(p.roots) < len(snap.Required) {
			return &MobileWindowError{snap.Required}
		}
		loaded := map[string]bool{}
		for _, id := range p.roots {
			loaded[id] = true
		}
		for i, id := range snap.Window {
			if !loaded[id] {
				snap.Window = snap.Window[:i]
				break
			}
		}
		for _, id := range ids {
			snap.RootByTask[id] = p.roots[p.priority[id]]
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		snap.Tasks, err = reader.listTasksLocked(ctx, `id IN (SELECT value FROM json_each(?))`, string(raw))
		if err != nil {
			return err
		}
		if len(snap.Tasks) != len(ids) {
			return errors.New("incomplete mobile task tree")
		}
		if err = snap.readPlans(ctx, tx, p.roots); err != nil {
			return err
		}
		return snap.readEvents(ctx, tx, string(raw))
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func (snap *MobileSnapshot) selectRoots(ctx context.Context, tx *sql.Tx, args []any, opt MobileSyncOptions) error {
	reasons := map[string][]string{}
	for id, r := range opt.Pending {
		reasons[id] = slices.Clone(r)
	}
	for _, id := range snap.Scope.ActiveTaskIDs {
		reasons[id] = append(reasons[id], "active")
	}
	for _, id := range snap.Scope.CleanupTaskIDs {
		reasons[id] = append(reasons[id], "cleanup")
	}
	for _, id := range opt.RefreshRootIDs {
		reasons[id] = append(reasons[id], "refresh")
	}
	for i, id := range snap.Window {
		if i == 0 {
			reasons[id] = append(reasons[id], "target")
		} else {
			reasons[id] = append(reasons[id], "window")
		}
	}
	raw, err := json.Marshal(reasons)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE sources(id,reason) AS (
 SELECT a.key,b.value FROM json_each(?5) a,json_each(a.value) b
 UNION ALL SELECT task_id,'command' FROM command_jobs WHERE state IN ('foreground','background')
 UNION ALL SELECT root_task_id,'plan' FROM task_plan_drafts WHERE state='awaiting_confirmation'
 UNION ALL SELECT attention_task_id,'loop' FROM loop_jobs WHERE attention_task_id<>''
 ), ancestors(id,parent_id,reason) AS (
 SELECT t.id,t.parent_id,a.reason FROM sources a CROSS JOIN tasks t ON t.id=a.id WHERE `+taskPageFilter+`
 UNION SELECT t.id,t.parent_id,a.reason FROM ancestors a JOIN tasks t ON t.id=a.parent_id WHERE `+taskPageFilter+` AND a.reason!='refresh'
 ), ranked AS (SELECT t.id,row_number() OVER(ORDER BY t.created_at,t.id) ordinal FROM tasks t WHERE `+pageRoots+`)
 SELECT a.id,r.ordinal,a.reason FROM ancestors a JOIN ranked r ON r.id=a.id WHERE a.parent_id='' ORDER BY r.ordinal,a.reason`, append(args, string(raw))...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var order []string
	for rows.Next() {
		var id, reason string
		var ordinal int
		if err = rows.Scan(&id, &ordinal, &reason); err != nil {
			return err
		}
		root, ok := snap.Roots[id]
		if !ok {
			root = MobileRoot{RootID: id, Ordinal: ordinal}
			order = append(order, id)
		}
		if reason != "window" {
			root.Reasons = append(root.Reasons, reason)
		}
		snap.Roots[id] = root
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, id := range opt.RefreshRootIDs {
		if !slices.Contains(snap.Roots[id].Reasons, "refresh") {
			return sql.ErrNoRows
		}
	}
	for _, id := range order {
		if r := snap.Roots[id]; len(r.Reasons) > 0 {
			snap.Required = append(snap.Required, r)
		}
	}
	return nil
}

func (snap *MobileSnapshot) readPlans(ctx context.Context, tx *sql.Tx, roots []string) error {
	raw, err := json.Marshal(roots)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT d.root_task_id,d.state FROM json_each(?) a CROSS JOIN task_plan_drafts d ON d.root_task_id=a.value WHERE d.state<>'superseded' ORDER BY d.root_task_id,d.revision`, string(raw))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			return err
		}
		snap.Plans[id] = state
	}
	return rows.Err()
}
