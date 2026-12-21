package store

import (
	"context"
	"database/sql"

	"botsteam/internal/core"
)

// BotMemoryOptions distinguishes an omitted value (inherit on replacement)
// from an explicit empty value. These controls are never part of a snapshot.
type BotMemoryOptions struct {
	Summary          *string             `json:"summary,omitempty"`
	SummaryConfirmed bool                `json:"summary_confirmed,omitempty"`
	PinTier          *core.MemoryPinTier `json:"pin_tier,omitempty"`
}

func validateTierRequest(scope core.MemoryScope, tier *core.MemoryPinTier, confirm bool) error {
	if tier == nil {
		return nil
	}
	if scope != core.ScopeEmployee || (*tier != core.MemoryPinNone && *tier != core.MemoryPinTitle && *tier != core.MemoryPinSummary) {
		return &MemoryInputError{"invalid_pin_tier", "pin_tier", "pin_tier requires employee scope and a valid tier"}
	}
	if confirm {
		return &MemoryInputError{"invalid_pin_transition", "pin_tier", "change pin_tier separately from confirmation"}
	}
	return nil
}
func validatePin(m *core.MemoryEntry) error {
	if m.PinTier == core.MemoryPinNone {
		return nil
	}
	if err := validateTierRequest(m.Scope, &m.PinTier, false); err != nil {
		return err
	}
	if m.Verification != core.VerificationRecorded && m.Verification != core.VerificationValidated {
		return &MemoryInputError{"invalid_pin_transition", "pin_tier", "only active experience may be pinned"}
	}
	return nil
}

func checkEmployeeCoreCapacityTx(ctx context.Context, tx *sql.Tx, next, old *core.MemoryEntry) error {
	if next.PinTier == core.MemoryPinNone {
		return nil
	}
	if err := validatePin(next); err != nil {
		return err
	}
	var total, summaries, titles int
	err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(pin_tier='summary'),0),coalesce(sum(pin_tier='title'),0)
 FROM memories WHERE scope='employee' AND employee_id=? AND verification IN ('recorded','validated') AND pin_tier<>'' AND id<>?`, next.EmployeeID, next.ID).Scan(&total, &summaries, &titles)
	if err != nil {
		return err
	}
	tier, count, limit := string(next.PinTier), titles, core.EmployeeCoreTitleLimit
	if next.PinTier == core.MemoryPinSummary {
		count, limit = summaries, core.EmployeeCoreSummaryLimit
	}
	if total >= core.EmployeeCoreLimit {
		tier, count, limit = "total", total, core.EmployeeCoreLimit
	}
	if count < limit {
		return nil
	}
	c := conflictTx(ctx, tx, old, "employee_core_limit")
	c.Tier, c.Count, c.Limit = tier, count, limit
	return c
}

func summarySyncRequired() error {
	return &MemoryInputError{"summary_sync_required", "summary", "content changed; update, clear or explicitly confirm the summary"}
}

// Called only after authorization and CAS, before same-content deduplication.
func prepareReplacementTx(ctx context.Context, tx *sql.Tx, next, target *core.MemoryEntry, w *memoryWrite) error {
	opts := w.options
	hasSummary := opts.Summary != nil || next.Summary != ""
	hasTier := opts.PinTier != nil || next.PinTier != core.MemoryPinNone
	if ContentKey(target.Content) != next.ContentKey {
		if target.Summary != "" && (!hasSummary || target.Summary == next.Summary) {
			if !opts.SummaryConfirmed {
				return summarySyncRequired()
			}
			next.Summary = target.Summary
			return validateSummary(next)
		}
		return nil
	}
	if next.Source != "bot" || (!hasSummary && !hasTier) {
		return nil
	}
	if w.editor == nil || w.editor.Type != "bot" || target.Scope != core.ScopeEmployee || target.Verification != core.VerificationRecorded || target.Title != next.Title {
		return ErrMemoryDenied
	}
	// Do not trust any other fields from the replacement form (especially
	// provenance, source project, aliases, kind and verification).
	m := *target
	if hasSummary {
		m.Summary = next.Summary
	}
	if hasTier {
		m.PinTier = next.PinTier
	}
	if !runtimeMemoryTextSafe(&m) {
		return ErrMemoryDenied
	}
	result := memoryResult(m, "", nil)
	if m.Summary != target.Summary || m.PinTier != target.PinTier {
		if err := persistMetadataTx(ctx, tx, &m, target, w.editor); err != nil {
			return err
		}
		result = memoryResult(m, "metadata", &MemoryRef{target.ID, target.Revision})
	}
	w.metadata = &result
	return nil
}
