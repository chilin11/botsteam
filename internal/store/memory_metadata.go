package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"botsteam/internal/core"
)

type MemoryMetadata struct {
	Summary          *string             `json:"summary,omitempty"`
	SummaryConfirmed bool                `json:"summary_confirmed,omitempty"`
	PinTier          *core.MemoryPinTier `json:"pin_tier,omitempty"`
	ProjectID        string              `json:"project_id"`
	ExpectedRevision int                 `json:"expected_revision"`
	Title            *string             `json:"title"`
	Kind             *string             `json:"kind"`
	Evidence         *string             `json:"evidence"`
	Aliases          *[]string           `json:"aliases"`
	Confirm          bool                `json:"confirm"`
}

type ManagedMemoryInput struct {
	MemoryMetadata
	EmployeeID string           `json:"employee_id"`
	Scope      core.MemoryScope `json:"scope"`
	Content    string           `json:"content"`
	ReplacesID string           `json:"replaces_id"`
}

func managedTarget(ctx context.Context, tx *sql.Tx, id, project string) (*core.MemoryEntry, error) {
	m, err := scanMemory(tx.QueryRowContext(ctx, `SELECT `+memoryColumns+` FROM memories WHERE id=? AND project_id=?`, id, project))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMemoryNotFound
	}
	return m, err
}

// The old replacement form sends the entire record, even when only metadata
// changed. Resolve its target before deduplication and under the same CAS.
func (s *Store) SaveManagedMemory(ctx context.Context, in ManagedMemoryInput) (MemoryWriteResult, error) {
	if in.Scope == "" {
		in.Scope = core.ScopeProject
	}
	return s.memoryTransaction(ctx, func(tx *sql.Tx) (MemoryWriteResult, error) {
		if in.ReplacesID != "" {
			target, err := managedTarget(ctx, tx, in.ReplacesID, in.ProjectID)
			if err != nil {
				return MemoryWriteResult{}, err
			}
			if target.EmployeeID != in.EmployeeID || target.Scope != in.Scope {
				return MemoryWriteResult{}, ErrMemoryNotFound
			}
			if in.ExpectedRevision != target.Revision {
				return MemoryWriteResult{}, conflictTx(ctx, tx, target, "revision_mismatch")
			}
			if inactiveMemory(target) {
				return MemoryWriteResult{}, conflictTx(ctx, tx, target, "inactive")
			}
			if ContentKey(in.Content) == ContentKey(target.Content) {
				return updateMetadataTx(ctx, tx, target, in.MemoryMetadata)
			}
		}
		if err := validateTierRequest(in.Scope, in.PinTier, in.Confirm); err != nil {
			return MemoryWriteResult{}, err
		}
		m := core.MemoryEntry{ProjectID: in.ProjectID, EmployeeID: in.EmployeeID, Scope: in.Scope, Content: in.Content, ReplacesID: in.ReplacesID, ExpectedRevision: in.ExpectedRevision, Source: "user", Verification: core.VerificationValidated}
		applyMetadata(&m, in.MemoryMetadata)
		return insertMemoryTx(ctx, tx, m, &MemoryEditor{Type: "user"}, BotMemoryOptions{Summary: in.Summary, PinTier: in.PinTier, SummaryConfirmed: in.SummaryConfirmed})
	})
}
func (s *Store) UpdateMemoryMetadata(ctx context.Context, id string, in MemoryMetadata) (MemoryWriteResult, error) {
	if id == "" || in.ExpectedRevision < 1 {
		return MemoryWriteResult{}, ErrMemoryInput
	}
	return s.memoryTransaction(ctx, func(tx *sql.Tx) (MemoryWriteResult, error) {
		m, err := managedTarget(ctx, tx, id, in.ProjectID)
		if err != nil {
			return MemoryWriteResult{}, err
		}
		return updateMetadataTx(ctx, tx, m, in)
	})
}
func applyMetadata(m *core.MemoryEntry, in MemoryMetadata) {
	if in.Title != nil {
		m.Title = *in.Title
	}
	if in.Kind != nil {
		m.Kind = strings.TrimSpace(*in.Kind)
	}
	if in.Evidence != nil {
		m.Evidence = *in.Evidence
	}
	if in.Aliases != nil {
		m.Aliases = *in.Aliases
	}
}
func updateMetadataTx(ctx context.Context, tx *sql.Tx, old *core.MemoryEntry, in MemoryMetadata) (MemoryWriteResult, error) {
	if old.Revision != in.ExpectedRevision {
		return MemoryWriteResult{}, conflictTx(ctx, tx, old, "revision_mismatch")
	}
	if inactiveMemory(old) {
		return MemoryWriteResult{}, conflictTx(ctx, tx, old, "inactive")
	}
	if err := validateTierRequest(old.Scope, in.PinTier, in.Confirm); err != nil {
		return MemoryWriteResult{}, err
	}
	m := *old
	if in.Summary != nil {
		m.Summary = *in.Summary
	}
	if in.PinTier != nil {
		m.PinTier = *in.PinTier
	}
	applyMetadata(&m, in)
	if in.Confirm {
		m.Verification = core.VerificationValidated
	}
	if m.Kind == CoreMemoryKind && m.Scope == core.ScopeProject && m.Verification != core.VerificationValidated && in.Kind != nil {
		return MemoryWriteResult{}, errors.Join(ErrMemoryInput, errors.New("confirm required for unverified core memory"))
	}
	if in.Aliases != nil {
		aliases, err := normalizeWriteAliases(m.Aliases)
		if err != nil {
			return MemoryWriteResult{}, errors.Join(ErrMemoryInput, err)
		}
		m.Aliases = aliases
	}
	// Validate on a copy. Defaults intended for new facts must not silently
	// rewrite provenance, legacy whitespace, evidence or a confirmed Bot source.
	checked := m
	checked.Source = "user_review"
	if err := validateMemory(&checked); err != nil {
		return MemoryWriteResult{}, errors.Join(ErrMemoryInput, err)
	}
	m.Summary = checked.Summary
	if in.Title != nil {
		m.Title = checked.Title
	}
	if in.Kind != nil {
		m.Kind = checked.Kind
	}
	if in.Evidence != nil {
		m.Evidence = strings.TrimSpace(*in.Evidence)
	}
	if m.Summary == old.Summary && m.PinTier == old.PinTier && m.Title == old.Title && m.Kind == old.Kind && m.Evidence == old.Evidence && m.Verification == old.Verification && slices.Equal(m.Aliases, old.Aliases) {
		return memoryResult(*old, "", nil), nil
	}
	editor := &MemoryEditor{Type: "user"}
	if old.Verification == core.VerificationCandidate && in.Confirm && old.ReplacesID != "" {
		// A pending legacy replacement must still honor its original target pin.
		if err := saveMemoryTx(ctx, tx, &m, true, &memoryWrite{editor: editor}); err != nil {
			return MemoryWriteResult{}, err
		}
	} else if err := persistMetadataTx(ctx, tx, &m, old, editor); err != nil {
		return MemoryWriteResult{}, err
	}
	return memoryResult(m, "metadata", &MemoryRef{old.ID, old.Revision}), nil
}

// A metadata-only write does not scan unrelated bodies, change the original
// source, or touch concurrent usage counters and the content key.
func persistMetadataTx(ctx context.Context, tx *sql.Tx, m, old *core.MemoryEntry, editor *MemoryEditor) error {
	if err := checkEmployeeCoreCapacityTx(ctx, tx, m, old); err != nil {
		return err
	}
	if err := checkCoreCapacity(ctx, tx, m, old); err != nil {
		if errors.Is(err, ErrCoreLimit) {
			return conflictTx(ctx, tx, old, "core_limit")
		}
		return err
	}
	aliases, err := json.Marshal(m.Aliases)
	if err != nil {
		return err
	}
	m.Revision++
	m.UpdatedAt = time.Now().UTC()
	res, err := tx.ExecContext(ctx, `UPDATE memories SET summary=?,pin_tier=?,title=?,kind=?,aliases_json=?,evidence=?,verification=?,search_text=?,revision=?,updated_at=? WHERE id=? AND project_id=? AND revision=?`, m.Summary, m.PinTier, m.Title, m.Kind, string(aliases), m.Evidence, m.Verification, SearchText(m.Title, m.Content, m.Aliases...), m.Revision, m.UpdatedAt, m.ID, m.ProjectID, old.Revision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrMemoryConflict
	}
	return snapshotEditedMemoryTx(ctx, tx, m, editor)
}
