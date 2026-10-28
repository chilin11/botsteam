package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"encoding/json"
)

type childDelivery struct {
	TaskID          string          `json:"task_id"`
	Status          core.TaskStatus `json:"status"`
	Summary         string          `json:"summary"`
	HandoffRevision int             `json:"handoff_revision,omitempty"`
	ChangedFiles    []string        `json:"changed_files,omitempty"`
	Evidence        string          `json:"test_evidence,omitempty"`
	Blockers        string          `json:"blockers,omitempty"`
	Truncated       bool            `json:"truncated,omitempty"`
	Source          string          `json:"source"`
}

// childrenWithDeliveries lists a parent's children and loads handoffs for terminal
// ones (list rows intentionally omit them; the 32-child budget bounds the reads).
func (e *Engine) childrenWithDeliveries(ctx context.Context, parentID string) ([]core.Task, error) {
	rows, err := e.store.ListSubtasks(ctx, parentID)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if !store.Terminal(rows[i].Status) {
			continue
		}
		complete, err := e.store.GetTask(ctx, rows[i].ID)
		if err != nil {
			return nil, err
		}
		if complete != nil {
			rows[i] = *complete
		}
	}
	return rows, nil
}

// maxResumeDeliveries matches the largest plan: 8 implementation tasks plus one review gate.
const maxResumeDeliveries = 9

// Deliver final persisted outcomes, not transcripts. Larger/older deliveries remain on demand.
func readyDeliveries(rows []core.Task) ([]childDelivery, []string) {
	out, omitted := []childDelivery{}, []string{}
	used := 2
	for index := len(rows) - 1; index >= 0; index-- {
		child := rows[index]
		if !store.Terminal(child.Status) {
			continue
		}
		if len(out) == maxResumeDeliveries {
			omitted = append(omitted, child.ID)
			continue
		}
		d := childDelivery{TaskID: child.ID, Status: child.Status, Summary: store.BoundText(child.ResultSummary, 1400), Source: "persisted model report; not independently verified"}
		d.Truncated = len(d.Summary) != len(child.ResultSummary)
		if h := child.Handoff; h != nil {
			d.HandoffRevision = h.Revision
			d.Evidence, d.Blockers = store.BoundText(h.TestEvidence, 240), store.BoundText(h.UnresolvedIssues, 240)
			for i, path := range h.ChangedFiles {
				if i == 6 {
					d.Truncated = true
					break
				}
				d.ChangedFiles = append(d.ChangedFiles, store.BoundText(path, 160))
			}
		}
		raw, _ := json.Marshal(d)
		if len(raw) > 2048 {
			d.ChangedFiles = nil
			d.Summary = store.BoundText(d.Summary, 800)
			d.Truncated = true
			raw, _ = json.Marshal(d)
		}
		for len(raw) > 2048 && len(d.Summary) > 0 {
			d.Summary = store.BoundText(d.Summary, len(d.Summary)/2)
			d.Evidence = store.BoundText(d.Evidence, 120)
			d.Blockers = store.BoundText(d.Blockers, 120)
			raw, _ = json.Marshal(d)
		}
		if len(raw) > 2048 {
			omitted = append(omitted, child.ID)
			continue
		}
		if used+len(raw)+1 > 12*1024 {
			omitted = append(omitted, child.ID)
			continue
		}
		used += len(raw) + 1
		out = append(out, d)
	}
	return out, omitted
}
