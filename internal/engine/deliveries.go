package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/store"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

type childDelivery struct {
	Headline          string          `json:"headline,omitempty"`
	EvidenceSource    string          `json:"evidence_source,omitempty"`
	Verdict           string          `json:"review_verdict,omitempty"`
	Reverify          bool            `json:"needs_reverify,omitempty"`
	Escalation        bool            `json:"needs_escalation,omitempty"`
	Applicability     string          `json:"applicability,omitempty"`
	Trimmed           []string        `json:"truncated_fields,omitempty"`
	TaskID            string          `json:"task_id"`
	Status            core.TaskStatus `json:"status"`
	Summary           string          `json:"summary"`
	HandoffRevision   int             `json:"handoff_revision,omitempty"`
	ChangedFiles      []string        `json:"changed_files,omitempty"`
	ChangedFilesTotal int             `json:"changed_files_total,omitempty"`
	Evidence          string          `json:"test_evidence,omitempty"`
	Blockers          string          `json:"blockers,omitempty"`
	Truncated         bool            `json:"truncated,omitempty"`
	Source            string          `json:"source"`
}

// childrenWithDeliveries lists a parent's children and attaches handoffs to
// terminal ones (list rows intentionally omit them) with one batched read.
func (e *Engine) childrenWithDeliveries(ctx context.Context, parentID string) ([]core.Task, error) {
	rows, err := e.store.ListSubtasks(ctx, parentID)
	if err != nil {
		return nil, err
	}
	finished := []string{}
	for _, row := range rows {
		if store.Terminal(row.Status) {
			finished = append(finished, row.ID)
		}
	}
	if len(finished) == 0 {
		return rows, nil
	}
	handoffs, err := e.store.TaskHandoffs(ctx, finished)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if store.Terminal(rows[i].Status) {
			rows[i].Handoff = handoffs[rows[i].ID]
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
	remaining := 0
	for i := range rows {
		if store.Terminal(rows[i].Status) {
			remaining++
		}
	}
	for index := len(rows) - 1; index >= 0; index-- {
		child := rows[index]
		if !store.Terminal(child.Status) {
			continue
		}
		if len(out) == maxResumeDeliveries {
			omitted = append(omitted, child.ID)
			continue
		}
		share := (12*1024-used)/min(remaining, maxResumeDeliveries-len(out)) - 1
		remaining--
		d := childDelivery{TaskID: child.ID, Status: child.Status, Summary: recapExcerpt(child.ResultSummary, 1400), Source: "persisted model report; not independently verified"}
		d.Truncated = d.Summary != child.ResultSummary || strings.HasSuffix(child.ResultSummary, "\n[bounded]")
		if h := child.Handoff; h != nil {
			d.HandoffRevision = h.Revision
			d.Evidence, d.Blockers = store.BoundText(h.TestEvidence, 240), store.BoundText(h.UnresolvedIssues, 240)
			d.Truncated = d.Truncated || d.Evidence != h.TestEvidence || d.Blockers != h.UnresolvedIssues
			d.ChangedFiles = h.ChangedFiles[:min(20, len(h.ChangedFiles))]
			if len(d.ChangedFiles) < len(h.ChangedFiles) {
				d.Truncated, d.ChangedFilesTotal = true, len(h.ChangedFiles)
			}
		}
		size := deliverySize(d)
		if size > 2048 {
			prose, _ := json.Marshal(d.Summary)
			factsLimit := 2048 - min(320, len(prose)-2)
			d.Truncated, d.Summary = true, ""
			if deliverySize(d) > factsLimit {
				files := d.ChangedFiles
				d.ChangedFiles = nil
				if deliverySize(d) > factsLimit {
					d.Evidence = store.BoundText(d.Evidence, 120)
					d.Blockers = store.BoundText(d.Blockers, 120)
				}
				if len(files) > 0 {
					d.ChangedFilesTotal = len(child.Handoff.ChangedFiles)
					d.fitFiles(files, factsLimit)
				}
			}
			d.fitSummary(child.ResultSummary, 2048)
			size = deliverySize(d)
		}
		// Share prose space across the batch without dropping file or check facts.
		if size > share && len(d.Summary) > 600 {
			compact := d
			compact.Truncated = true
			compact.fitSummary(child.ResultSummary, share)
			if len(compact.Summary) >= 320 {
				d = compact
				size = deliverySize(d)
			}
		}
		if size > 2048 || used+size+1 > 12*1024 {
			omitted = append(omitted, child.ID)
			continue
		}
		used += size + 1
		out = append(out, d)
	}
	return out, omitted
}

// Cursor values are opaque content versions, not model-written completion flags.
// Only entries actually put into the prompt are candidates for acknowledgement.
func readyDeliveriesSince(rows []core.Task, cursor map[string]string) ([]childDelivery, []string, map[string]string) {
	if len(cursor) > 32 {
		cursor = nil
	}
	unseen := make([]core.Task, 0, len(rows))
	versions, next := map[string]string{}, map[string]string{}
	for _, row := range rows {
		if !store.Terminal(row.Status) {
			continue
		}
		version := deliveryVersion(row)
		versions[row.ID] = version
		if cursor[row.ID] == version {
			next[row.ID] = version
		} else {
			unseen = append(unseen, row)
		}
	}
	deliveries, omitted := readyDeliveries(unseen)
	for _, delivery := range deliveries {
		next[delivery.TaskID] = versions[delivery.TaskID]
	}
	return deliveries, omitted, next
}

// A matching cursor proves only that the same report was already supplied.
// A later handoff touching the same file may invalidate that report and its
// downstream checks. Hints never mark checks passed, revoke approvals, resend
// bodies or dispatch work. Full handoffs are available even for omitted rows.
func resumedChildStates(rows []core.Task, cursor, next map[string]string) []childState {
	states := make([]childState, len(rows))
	for i, row := range rows {
		states[i] = childStatus(row)
	}
	for i, g := range reviewGates(rows) {
		states[i].Verdict, states[i].Reverify = g.Verdict, g.NeedsReverify
	}
	if len(cursor) > 32 {
		cursor = nil
	}
	latest := map[string]time.Time{}
	for _, row := range rows {
		if row.Handoff == nil {
			continue
		}
		for _, path := range row.Handoff.ChangedFiles {
			key := deliveryPathKey(path)
			if row.Handoff.CreatedAt.After(latest[key]) {
				latest[key] = row.Handoff.CreatedAt
			}
		}
	}
	// Track when each input changed. A later fix or a fresh validation
	// assigned after it must not inherit an old warning forever.
	changedAt := map[string]time.Time{}
	for _, row := range rows {
		if row.Handoff == nil {
			continue
		}
		changedAt[row.ID] = row.Handoff.CreatedAt
		for _, path := range row.Handoff.ChangedFiles {
			if at := latest[deliveryPathKey(path)]; at.After(changedAt[row.ID]) {
				changedAt[row.ID] = at
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for _, row := range rows {
			for _, dep := range row.DependencyTaskIDs {
				if at := changedAt[dep]; at.After(changedAt[row.ID]) {
					changedAt[row.ID], changed = at, true
				}
			}
		}
	}
	for i, row := range rows {
		if row.Status != core.TaskCompleted || row.Handoff == nil || takeoverStopped(row.Control) {
			continue
		}
		// Send a warning even on cold reconstruction or first delivery: the
		// same batch can include an old check and a newer fix. Only suggest
		// reuse on a confirmed cursor match, never for an inconclusive gate.
		switch {
		case changedAt[row.ID].After(row.Handoff.CreatedAt):
			states[i].PriorDelivery = "check_changed_scope_before_reuse"
		case row.Kind == core.TaskKindReview && states[i].Verdict != "APPROVE":
			continue
		case cursor[row.ID] != "" && cursor[row.ID] == next[row.ID] && row.Handoff.UnresolvedIssues == "" && !needsCapabilityEscalation(&row, row.ResultSummary):
			states[i].PriorDelivery = "reuse_if_still_applicable"
		}
	}
	return states
}

func deliveryPathKey(path string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(path, `\`, "/"), "./"))
}

func deliveryVersion(task core.Task) string {
	// Terminal summaries are immutable and each persisted handoff replacement
	// advances revision. ResumeChildren can skip already supplied bodies in SQL.
	if h := task.Handoff; h != nil && h.Revision > 0 && !h.CreatedAt.IsZero() {
		return string(task.Status) + ":" + strconv.Itoa(h.Revision)
	}
	raw, _ := json.Marshal(struct {
		Status  core.TaskStatus       `json:"status"`
		Summary string                `json:"summary"`
		Handoff *core.HandoffContract `json:"handoff"`
	}{task.Status, task.ResultSummary, task.Handoff})
	return shortHash(string(raw))
}

// priorTurn is one earlier request of the same conversation, for continuity only.
type priorTurn struct {
	TaskID  string          `json:"task_id"`
	Request string          `json:"request"`
	Status  core.TaskStatus `json:"status"`
	Outcome string          `json:"outcome,omitempty"`
}

const (
	recapTurns  = 4
	recapBudget = 3 * 1024
)

func skipRecapTurn(r store.PriorTurn, retryOf string) bool {
	return r.TaskID == retryOf || strings.HasPrefix(r.Request, "[Pivot] ")
}

// Engine diagnostics belong in the execution record, not in a new model's
// conversation history. Keep the failed status and any actual delivery.
func recapOutcome(r store.PriorTurn) string {
	text := strings.TrimSpace(r.Outcome)
	if r.Status == core.TaskFailed && strings.HasPrefix(text, "Execution failed: ") {
		return ""
	}
	return text
}

// conversationRecap gives a new root request the last few settled turns of its own
// conversation (project thread, or this Bot's direct chat), oldest first, bounded to
// 3 KiB of JSON by dropping the oldest. A continuation excludes its source, whose WIP
// is already in the brief. Members get nothing: the Leader writes their briefs.
func (e *Engine) conversationRecap(ctx context.Context, task *core.Task, retryOf string) ([]priorTurn, error) {
	if e.store == nil || task.ParentID != "" {
		return nil, nil
	}
	if e.privateMemoryEpoch(ctx, task.ProjectID) != 0 {
		return nil, nil
	}
	rows, err := e.store.PriorTurns(ctx, task, recapTurns+1)
	if err != nil {
		return nil, err
	}
	out := []priorTurn{}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if skipRecapTurn(r, retryOf) {
			continue
		}
		request := r.Description
		if strings.TrimSpace(request) == "" {
			request = r.Request
		}
		out = append(out, priorTurn{TaskID: r.TaskID, Request: store.BoundText(strings.TrimSpace(request), 400), Status: r.Status, Outcome: store.BoundText(recapOutcome(r), 700)})
	}
	if len(out) > recapTurns {
		out = out[len(out)-recapTurns:]
	}
	for len(out) > 0 {
		raw, _ := json.Marshal(out)
		if len(raw) <= recapBudget {
			break
		}
		out = out[1:]
	}
	return out, nil
}
