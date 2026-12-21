package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"botsteam/internal/core"
)

type MemoryCoreStatus struct {
	ProjectID    string          `json:"project_id"`
	MaxItems     int             `json:"max_items"`
	BudgetBytes  int             `json:"budget_bytes"`
	ActiveCount  int             `json:"active_count"`
	LastBoundary *BoundarySource `json:"last_boundary"`
	Items        []CoreItem      `json:"items"`
}
type BoundarySource struct {
	TaskID      string    `json:"task_id"`
	RunID       string    `json:"run_id"`
	Round       int       `json:"round"`
	AcceptedAt  time.Time `json:"accepted_at"`
	PackedBytes int       `json:"packed_bytes"`
}
type CoreItem struct {
	core.MemorySummaryView
	Summary          string `json:"summary"`
	ID               string `json:"id"`
	Revision         int    `json:"revision"`
	Title            string `json:"title"`
	Delivery         string `json:"delivery"`
	ProvidedRevision int    `json:"provided_revision,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

// Use only the latest accepted boundary, never attempted run_prompt_input or
// a prior round's exposures. An empty core block does not imply redelivery.
func (s *Store) ProjectCoreStatus(ctx context.Context, project, task string) (MemoryCoreStatus, error) {
	out := MemoryCoreStatus{ProjectID: project, MaxItems: MaxCoreMemories, BudgetBytes: core.MemoryCoreBudget, Items: []CoreItem{}}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE id=? AND (?='' OR EXISTS(SELECT 1 FROM tasks WHERE id=? AND project_id=?)))`, project, task, task, project).Scan(&exists)
	if err != nil {
		return out, err
	}
	if !exists {
		return out, ErrMemoryNotFound
	}
	var source BoundarySource
	var raw string
	err = s.db.QueryRowContext(ctx, `SELECT e.task_id,e.run_id,e.created_at,e.payload FROM events e JOIN tasks t ON e.task_id=t.id WHERE t.project_id=? AND (?='' OR e.task_id=?) AND e.type='memory_boundary' ORDER BY e.id DESC LIMIT 1`, project, task, task).Scan(&source.TaskID, &source.RunID, &source.AcceptedAt, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	var receipt core.MemoryBoundaryReceipt
	if err == nil && json.Unmarshal([]byte(raw), &receipt) == nil && receipt.Round > 0 && receipt.PackedBytes >= 0 && receipt.PackedBytes <= core.MemoryCoreBudget && source.RunID != "" {
		source.Round, source.PackedBytes = receipt.Round, receipt.PackedBytes
		out.LastBoundary = &source
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE project_id=? AND scope='project' AND verification='validated' AND kind=? ORDER BY created_at,id`, project, CoreMemoryKind)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanMemory(rows)
		if err != nil {
			return out, err
		}
		item := CoreItem{ID: m.ID, Revision: m.Revision, Title: m.Title, Delivery: "unknown", MemorySummaryView: labelSummaryView(*m)}
		if item.SummarySource == "authored" {
			item.Summary = m.Summary
		}
		if out.ActiveCount >= MaxCoreMemories {
			item.Delivery, item.Reason = "overflow", "slot_limit"
		} else if out.LastBoundary != nil {
			item.Delivery = "pending"
			for _, row := range receipt.Core {
				if row.ID == item.ID && row.Revision > 0 {
					switch row.Representation {
					case "full", "card", "ref_only":
						item.ProvidedRevision = row.Revision
						if row.Revision == item.Revision {
							item.Delivery = row.Representation
						}
					}
				}
			}
			for _, row := range receipt.Overflow {
				if row.ID == item.ID && row.Revision == item.Revision && row.Reason == "byte_budget" {
					item.Delivery, item.Reason = "overflow", row.Reason
				}
			}
		}
		out.Items = append(out.Items, item)
		out.ActiveCount++
	}
	return out, rows.Err()
}
