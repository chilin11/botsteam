package engine

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Only explicitly approved Pi leaders enter this path. Read the full handoff
// projection, including headline and settlement time, in two bounded batches.
func (e *Engine) structuredResume(ctx context.Context, t *core.Task, cursor map[string]string, readRoot string) (string, map[string]string, error) {
	rows, err := e.childrenWithDeliveries(ctx, t.ID)
	if err != nil {
		return "", nil, err
	}
	states, deliveries, omitted, next, err := e.structuredPacket(ctx, t, rows, cursor)
	if err != nil {
		return "", nil, err
	}
	return e.renderResume(ctx, t, rows, states, deliveries, omitted, next, readRoot)
}
func (e *Engine) structuredPacket(ctx context.Context, t *core.Task, rows []core.Task, cursor map[string]string) ([]childState, []childDelivery, []string, map[string]string, error) {
	if len(cursor) > 32 {
		cursor = nil
	}
	confirmed := map[string]string{}
	for _, r := range rows {
		if store.Terminal(r.Status) && cursor[r.ID] == deliveryVersion(r) {
			confirmed[r.ID] = cursor[r.ID]
		}
	}
	states, err := e.deliveryStates(ctx, t, rows, cursor, confirmed)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	out, omitted, next := packStructuredDeliveries(rows, states, cursor)
	return states, out, omitted, next, nil
}
func deliverySize(d childDelivery) int { b, _ := json.Marshal(d); return len(b) }

// The conclusion usually opens a report; checks and limitations often close it.
// Charge the JSON-escaped size, including the omission marker.
func (d *childDelivery) fitSummary(text string, limit int) {
	d.Summary = ""
	room := limit - deliverySize(*d)
	if room <= 0 {
		return
	}
	n := sort.Search(min(room, len(text)), func(i int) bool {
		d.Summary = recapExcerpt(text, i+1)
		return deliverySize(*d) > limit
	})
	d.Summary = recapExcerpt(text, n)
}

func (d *childDelivery) markTrimmed(field string) {
	d.Truncated = true
	d.Trimmed = append(d.Trimmed, field)
}
func (d *childDelivery) fitText(field *string, text string, limit int) {
	*field = text
	if deliverySize(*d) <= limit {
		return
	}
	chars := []rune(text)
	n := sort.Search(len(chars), func(i int) bool { *field = string(chars[:i+1]); return deliverySize(*d) > limit })
	*field = string(chars[:n])
}
func structuredFacts(t core.Task, state childState, g reviewGate) childDelivery {
	d := childDelivery{TaskID: t.ID, Status: t.Status, Source: "persisted model report; not independently verified", Applicability: state.Applicability, Escalation: needsCapabilityEscalation(&t, t.ResultSummary)}
	if d.Applicability == "" && state.PriorDelivery == "check_changed_scope_before_reuse" {
		d.Applicability = state.PriorDelivery
	}
	if t.Kind == core.TaskKindReview {
		d.Verdict = g.Verdict
		d.Reverify = g.NeedsReverify
		if d.Reverify {
			d.Blockers = g.Reason
		}
	}
	if h := t.Handoff; h != nil {
		d.HandoffRevision = h.Revision
		d.Headline = h.Headline
		d.ChangedFiles = h.ChangedFiles
		d.ChangedFilesTotal = len(h.ChangedFiles)
		d.Evidence = h.TestEvidence
		if h.UnresolvedIssues != "" {
			d.Blockers = h.UnresolvedIssues
		}
		if d.Evidence != "" {
			d.EvidenceSource = "self_reported"
			if strings.HasPrefix(d.Evidence, "Engine observed") {
				d.EvidenceSource = "engine_observation_only"
			}
		}
	}
	if t.ResultSummary != "" {
		d.markTrimmed("summary")
	}
	if deliverySize(d) <= 2048 {
		return d
	}
	files := d.ChangedFiles
	d.ChangedFiles = nil
	if len(files) > 0 {
		d.markTrimmed("changed_files")
	}
	if deliverySize(d) > 2048 {
		evidence, blockers := d.Evidence, d.Blockers
		d.Evidence = ""
		d.Blockers = ""
		if blockers != "" {
			d.markTrimmed("blockers")
		}
		if evidence != "" {
			d.markTrimmed("test_evidence")
		}
		budget := 2048
		if evidence != "" {
			budget -= min(320, len(evidence)+22)
		}
		d.fitText(&d.Blockers, blockers, budget)
		d.fitText(&d.Evidence, evidence, 2048)
		if d.Blockers == blockers {
			d.Trimmed = slices.DeleteFunc(d.Trimmed, func(x string) bool { return x == "blockers" })
		}
		if d.Evidence == evidence {
			d.Trimmed = slices.DeleteFunc(d.Trimmed, func(x string) bool { return x == "test_evidence" })
		}
	}
	d.fitFiles(files, 2048)
	return d
}

// Paths are identifiers, not prose. Skip a path that does not fit; never clip it.
func (d *childDelivery) fitFiles(files []string, limit int) {
	for _, file := range files {
		d.ChangedFiles = append(d.ChangedFiles, file)
		if deliverySize(*d) > limit {
			d.ChangedFiles = d.ChangedFiles[:len(d.ChangedFiles)-1]
		}
	}
}
func deliveryRisk(d childDelivery) bool {
	return d.Status != core.TaskCompleted || d.Reverify || d.Escalation || d.Blockers != "" || d.Applicability != ""
}
func packStructuredDeliveries(rows []core.Task, states []childState, cursor map[string]string) ([]childDelivery, []string, map[string]string) {
	if len(cursor) > 32 {
		cursor = nil
	}
	gates := reviewGates(rows)
	next := map[string]string{}
	versions := map[string]string{}
	summaries := map[string]string{}
	var candidates []childDelivery
	for i := len(rows) - 1; i >= 0; i-- {
		t := rows[i]
		if !store.Terminal(t.Status) {
			continue
		}
		v := deliveryVersion(t)
		if v == cursor[t.ID] {
			next[t.ID] = v
			continue
		}
		versions[t.ID] = v
		summaries[t.ID] = t.ResultSummary
		var st childState
		if i < len(states) {
			st = states[i]
		}
		candidates = append(candidates, structuredFacts(t, st, gates[i]))
	}
	sort.SliceStable(candidates, func(i, j int) bool { return deliveryRisk(candidates[i]) && !deliveryRisk(candidates[j]) })
	left := 12*1024 - 2
	out := []childDelivery{}
	omitted := []string{}
	for _, d := range candidates {
		n := deliverySize(d)
		if len(out) > 0 {
			n++
		}
		if n > left || deliverySize(d) > 2048 || len(out) >= maxResumeDeliveries {
			omitted = append(omitted, d.TaskID)
			continue
		}
		out = append(out, d)
		left -= n
		next[d.TaskID] = versions[d.TaskID]
	}
	// Reserve all included facts before spending any bytes on prose.
	for i := range out {
		d := &out[i]
		text := summaries[d.TaskID]
		if text == "" {
			continue
		}
		before := deliverySize(*d)
		limit := min(2048, before+left/(len(out)-i))
		full := *d
		full.Summary = text
		full.Trimmed = d.Trimmed[1:]
		full.Truncated = len(full.Trimmed) > 0 || strings.HasSuffix(text, "\n[bounded]")
		if deliverySize(full) <= limit {
			*d = full
		} else {
			d.fitSummary(text, limit)
		}
		left -= deliverySize(*d) - before
	}
	return out, omitted, next
}
