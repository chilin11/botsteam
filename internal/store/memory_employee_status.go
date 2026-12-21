package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"botsteam/internal/core"
)

const EmployeeCoreVersion = 1

// Embed next to core.MemoryBoundaryReceipt in the accepted event. Never add
// text or provenance here. Policy-limited opaque rows omit their original tier.
type EmployeeBoundaryReceipt struct {
	EmployeeCoreVersion    int                `json:"employee_core_version"`
	EmployeePackedBytes    int                `json:"employee_packed_bytes"`
	EmployeeBudgetBytes    int                `json:"employee_budget_bytes"`
	EmployeeMaxItems       int                `json:"employee_max_items"`
	EmployeePolicyRevision int64              `json:"employee_policy_revision"`
	EmployeeCore           []EmployeeExposure `json:"employee_core"`
	EmployeeOverflow       []EmployeeExposure `json:"employee_overflow"`
}
type EmployeeExposure struct {
	ID             string             `json:"id"`
	Revision       int                `json:"revision"`
	PinTier        core.MemoryPinTier `json:"pin_tier,omitempty"`
	Representation string             `json:"representation,omitempty"`
	Reason         string             `json:"reason,omitempty"`
}

type EmployeeCoreCounts struct {
	Summary int `json:"summary"`
	Title   int `json:"title"`
	Total   int `json:"total"`
}
type EmployeeCoreStatus struct {
	ProjectID    string             `json:"project_id"`
	EmployeeID   string             `json:"employee_id"`
	Policy       MemoryPolicy       `json:"policy"`
	Limits       EmployeeCoreCounts `json:"limits"`
	Counts       EmployeeCoreCounts `json:"counts"`
	BudgetBytes  int                `json:"budget_bytes"`
	LastBoundary *BoundarySource    `json:"last_boundary"`
	Items        []EmployeeCoreItem `json:"items"`
}
type EmployeeCoreItem struct {
	MemoryRef
	ProjectID         string           `json:"project_id"`
	EmployeeID        string           `json:"employee_id"`
	Scope             core.MemoryScope `json:"scope"`
	Source            string           `json:"source"`
	SourceProjectName string           `json:"source_project_name,omitempty"`
	Title             string           `json:"title"`
	Summary           string           `json:"summary"`
	core.MemorySummaryView
	PinTier          core.MemoryPinTier      `json:"pin_tier"`
	Verification     core.VerificationStatus `json:"verification"`
	Delivery         string                  `json:"delivery"`
	Reason           string                  `json:"reason,omitempty"`
	ProvidedRevision int                     `json:"provided_revision,omitempty"`
	FreshnessInput   core.MemoryEntry        `json:"-"`
	Freshness        any                     `json:"freshness,omitempty"`
}

// Management counts are global to a stable employee, including pins currently
// blocked by the receiving project. Never reuse this query for runtime access.
func (s *Store) EmployeeCoreStatus(ctx context.Context, project, employee, task string) (EmployeeCoreStatus, error) {
	out := EmployeeCoreStatus{ProjectID: project, EmployeeID: employee, BudgetBytes: core.EmployeeCoreBudget, Limits: EmployeeCoreCounts{core.EmployeeCoreSummaryLimit, core.EmployeeCoreTitleLimit, core.EmployeeCoreLimit}, Items: []EmployeeCoreItem{}}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var exists bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM employees WHERE id=? AND (?='' OR EXISTS(SELECT 1 FROM tasks WHERE id=? AND project_id=? AND assigned_employee_id=?)))`, employee, task, task, project, employee).Scan(&exists)
	if err != nil {
		return out, err
	}
	if !exists || employee == "" || project == "" {
		return out, ErrMemoryNotFound
	}
	out.Policy, err = memoryPolicyFor(ctx, tx, project)
	if err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE scope='employee' AND employee_id=? AND `+employeePinsSQL+employeePinOrder, employee)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	pending := map[string]int{}
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return out, err
		}
		item := EmployeeCoreItem{MemoryRef: MemoryRef{m.ID, m.Revision}, ProjectID: m.ProjectID, EmployeeID: employee, Scope: m.Scope, Source: m.Source, PinTier: m.PinTier, Verification: m.Verification, Delivery: "unknown"}
		if m.PinTier == core.MemoryPinSummary {
			out.Counts.Summary++
		} else {
			out.Counts.Title++
		}
		out.Counts.Total++
		if runtimeMemoryTextSafe(m) {
			item.Title, item.Summary, item.MemorySummaryView = m.Title, m.Summary, summaryView(*m)
			item.FreshnessInput = core.MemoryEntry{ProjectID: m.ProjectID, Title: m.Title, Content: m.Content, Summary: m.Summary, UpdatedAt: m.UpdatedAt, Verification: m.Verification}
			pending[m.ID] = len(out.Items)
		}
		if item.cross(project) && out.Policy.CrossProject == MemoryOff {
			item.Delivery, item.Reason = "blocked", "policy_off"
			delete(pending, m.ID)
		}
		out.Items = append(out.Items, item)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if err := out.sourceNames(ctx, tx); err != nil {
		return EmployeeCoreStatus{}, err
	}
	if err := out.readReceipts(ctx, tx, task, pending); err != nil {
		return EmployeeCoreStatus{}, err
	}
	return out, nil
}

// A deleted source retains its original ID but has no resolvable name. Only
// the receiving project participates in the policy and task checks.
func (out *EmployeeCoreStatus) sourceNames(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT id,name,root_path,mode,default_employee_id FROM projects WHERE id IN (
 SELECT project_id FROM memories WHERE scope='employee' AND employee_id=? AND `+employeePinsSQL+`)`, out.EmployeeID)
	if err != nil {
		return err
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var p core.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.RootPath, &p.Mode, &p.DefaultEmployeeID); err != nil {
			return err
		}
		if core.IsDirectorylessProject(&p) {
			p.Name = "no-workspace"
		}
		names[p.ID] = p.Name
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range out.Items {
		out.Items[i].SourceProjectName = names[out.Items[i].ProjectID]
	}
	return nil
}

func (item EmployeeCoreItem) cross(project string) bool {
	return item.ProjectID != "" && item.ProjectID != project
}

// Only memory_boundary is emitted after ACK. Join both identities: a run from
// another task or a prior assignee is not evidence even if the IDs coincide.
func (out *EmployeeCoreStatus) readReceipts(ctx context.Context, tx *sql.Tx, task string, pending map[string]int) error {
	rows, err := tx.QueryContext(ctx, `SELECT e.task_id,e.run_id,e.created_at,e.payload FROM events e
 JOIN tasks t ON t.id=e.task_id JOIN runs r ON r.id=e.run_id AND r.task_id=t.id AND r.employee_id=t.assigned_employee_id
 WHERE t.project_id=? AND t.assigned_employee_id=? AND (?='' OR t.id=?) AND e.type='memory_boundary'
 AND instr(e.payload,'employee_core_version')>0 ORDER BY e.id DESC`, out.ProjectID, out.EmployeeID, task, task)
	if err != nil {
		return err
	}
	defer rows.Close()
	current := make(map[string]int, len(out.Items))
	for _, item := range out.Items {
		current[item.ID] = item.Revision
	}
	for rows.Next() {
		var src BoundarySource
		var raw []byte
		if err := rows.Scan(&src.TaskID, &src.RunID, &src.AcceptedAt, &raw); err != nil {
			return err
		}
		var ack struct {
			Round int `json:"round"`
			EmployeeBoundaryReceipt
		}
		ack.EmployeePolicyRevision = -1
		ack.EmployeePackedBytes = -1
		if strings.TrimSpace(src.RunID) == "" || src.AcceptedAt.IsZero() || json.Unmarshal(raw, &ack) != nil || ack.Round <= 0 || ack.EmployeePolicyRevision > out.Policy.Revision || !ack.valid(current) {
			continue
		}
		if out.LastBoundary == nil {
			src.Round, src.PackedBytes = ack.Round, ack.EmployeePackedBytes
			out.LastBoundary = &src
		}
		for _, list := range [][]EmployeeExposure{ack.EmployeeCore, ack.EmployeeOverflow} {
			for _, row := range list {
				i, ok := pending[row.ID]
				if !ok {
					continue
				}
				item := &out.Items[i]
				delete(pending, row.ID)
				item.applyReceipt(out.Policy, ack.EmployeePolicyRevision, row)
			}
		}
		if len(pending) == 0 {
			break
		}
	}
	if out.LastBoundary != nil {
		for _, i := range pending {
			out.Items[i].Delivery = "pending"
		}
	}
	return rows.Err()
}

func (a EmployeeBoundaryReceipt) valid(current map[string]int) bool {
	if a.EmployeeCoreVersion != EmployeeCoreVersion || a.EmployeeBudgetBytes != core.EmployeeCoreBudget || a.EmployeeMaxItems != core.EmployeeCoreLimit || a.EmployeePolicyRevision < 0 || a.EmployeePackedBytes < 0 || a.EmployeePackedBytes > core.EmployeeCoreBudget {
		return false
	}
	if len(a.EmployeeCore) > core.EmployeeCoreLimit || len(a.EmployeeCore)+len(a.EmployeeOverflow) == 0 || (len(a.EmployeeCore) == 0) != (a.EmployeePackedBytes == 0) {
		return false
	}
	seen := map[string]bool{}
	for i, list := range [][]EmployeeExposure{a.EmployeeCore, a.EmployeeOverflow} {
		for _, r := range list {
			if revision, known := current[r.ID]; known && r.Revision > revision {
				return false
			}
			if seen[r.ID] || !validMemoryRef(MemoryRef{r.ID, r.Revision}) || r.PinTier != "" && r.PinTier != core.MemoryPinSummary && r.PinTier != core.MemoryPinTitle {
				return false
			}
			seen[r.ID] = true
			if i == 1 {
				if r.Representation != "" || r.Reason != "byte_budget" && r.Reason != "slot_limit" {
					return false
				}
				continue
			}
			switch r.Representation {
			case "summary":
				if r.PinTier != core.MemoryPinSummary || r.Reason != "" && r.Reason != "policy_summary" {
					return false
				}
			case "title":
				if !(r.PinTier == core.MemoryPinTitle && (r.Reason == "" || r.Reason == "policy_summary") || r.PinTier == core.MemoryPinSummary && r.Reason == "byte_budget") {
					return false
				}
			case "ref_only":
				if r.Reason != "byte_budget" && !(r.PinTier == "" && (r.Reason == "" || r.Reason == "policy_ref_only")) {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}
func (item *EmployeeCoreItem) applyReceipt(policy MemoryPolicy, revision int64, row EmployeeExposure) {
	cross := item.cross(policy.ProjectID)
	if row.Revision != item.Revision || cross && revision != policy.Revision {
		item.Delivery = "pending"
		if row.Representation != "" {
			item.ProvidedRevision = row.Revision
		}
		return
	}
	opaque := cross && policy.CrossProject == MemoryRefOnly
	redactedBudgetRef := cross && row.Representation == MemoryRefOnly && row.Reason == "byte_budget" && row.PinTier == ""
	if opaque && row.PinTier != "" || !opaque && !redactedBudgetRef && row.PinTier != item.PinTier {
		return
	}
	if row.Representation == "" {
		item.Delivery, item.Reason = "overflow", row.Reason
		return
	}
	if opaque {
		if row.Representation != MemoryRefOnly || row.Reason == "byte_budget" {
			return
		}
		row.Reason = "policy_ref_only"
	} else if cross && row.Representation != MemoryRefOnly {
		if row.Representation != string(item.PinTier) {
			return
		}
		row.Reason = "policy_summary"
	} else if strings.HasPrefix(row.Reason, "policy_") {
		return
	}
	item.Delivery, item.Reason, item.ProvidedRevision = row.Representation, row.Reason, row.Revision
}
