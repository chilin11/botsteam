package engine

import (
	"encoding/json"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

// Project only after hybrid ranking. Reserve usable references first so a
// large earlier match can never displace the remaining top-ranked candidates.
func packMemoryL2(mems []core.MemoryEntry, query string, t *core.Task, opts memoryPacking) []recalledMemory {
	out := make([]recalledMemory, 0, 5)
	var candidates []core.MemoryEntry
	fits := func(rows []recalledMemory) bool {
		b, err := json.Marshal(rows)
		return err == nil && len(b) <= knowledgeBudget
	}
	for _, m := range mems {
		if m.ID == "" || len(m.ID) > 128 || m.Revision < 1 || m.Verification != core.VerificationValidated && m.Verification != core.VerificationRecorded {
			continue
		}
		trial := append(out, recalledMemory{ID: m.ID, Revision: m.Revision, Representation: "deferred", ReadRequired: true})
		if !fits(trial) {
			continue
		}
		out = trial
		candidates = append(candidates, m)
		if len(out) == 5 {
			break
		}
	}
	for i, m := range candidates {
		base, _ := memoryForRecall(m, t, nil)
		summary, source := store.EffectiveMemorySummary(m)
		row := recalledMemory{ID: m.ID, Revision: m.Revision, Scope: m.Scope, Kind: m.Kind, Verification: m.Verification, Trust: base.Trust, Title: m.Title, Source: m.Source, ProjectID: base.ProjectID, Retrieval: m.Retrieval, Summary: summary, SummarySource: source, Representation: memoryCardRepresentation, ReadRequired: true}
		if row.ProjectID != "" && opts.projectName != nil {
			row.LearnedIn = opts.projectName(row.ProjectID)
		}
		if opts.currentEnv != nil {
			row.Applicability = memoryApplicability(m.SourceEnvironment, *opts.currentEnv)
		}
		if opts.freshness != nil {
			row.Freshness = opts.freshness(m)
		}
		if row.Snippet = store.MemorySnippet(m, query); row.Snippet != "" {
			row.Representation = "snippet"
		}
		minimal := out[i]
		out[i] = row
		if !fits(out) {
			out[i].Snippet = ""
			out[i].Representation = memoryCardRepresentation
			if !fits(out) {
				out[i] = minimal
			}
		}
	}
	return out
}
