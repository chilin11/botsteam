package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
)

const MaxResolveRefs = 64

type ResolvedMemory struct {
	MemoryRef
	core.MemorySummaryView
	Summary             *string                 `json:"summary,omitempty"`
	PinTier             *core.MemoryPinTier     `json:"pin_tier,omitempty"`
	State               string                  `json:"state"`
	Title               string                  `json:"title,omitempty"`
	Scope               core.MemoryScope        `json:"scope,omitempty"`
	Kind                string                  `json:"kind,omitempty"`
	Verification        core.VerificationStatus `json:"verification,omitempty"`
	CurrentRevision     int                     `json:"current_revision,omitempty"`
	CurrentVerification core.VerificationStatus `json:"current_verification,omitempty"`
	UpdatedAt           *time.Time              `json:"updated_at,omitempty"`
	AuthorEmployeeID    string                  `json:"author_employee_id,omitempty"`
}

func validMemoryRef(ref MemoryRef) bool {
	return len(ref.ID) <= 128 && strings.TrimSpace(ref.ID) != "" && utf8.ValidString(ref.ID) && strings.IndexFunc(ref.ID, unicode.IsControl) < 0 && ref.Revision > 0
}
func memoryAudience(ctx context.Context, tx *sql.Tx, project, task string) (core.Task, error) {
	var t core.Task
	err := tx.QueryRowContext(ctx, `SELECT id,project_id,conversation_id,assigned_employee_id FROM tasks WHERE id=? AND project_id=?`, task, project).Scan(&t.ID, &t.ProjectID, &t.ConversationID, &t.AssignedEmployeeID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && t.AssignedEmployeeID == "" {
		return t, ErrMemoryNotFound
	}
	return t, err
}

// 0 = ordinary, 1 = only title, 2 = only conclusion, 3 = opaque. A single
// opaque exposure dominates later opt-ins and all other exposures. The same
// expression protects feedback CAS, including guesses at a different revision.
const opaqueExposure = 3

func restrictedMemorySQL(revisions string) string {
	return `CASE WHEN v.scope='employee' AND v.project_id<>'' AND v.project_id<>? THEN
 CASE WHEN (` + policyValueSQL + `)='summary' THEN COALESCE((
 SELECT max(CASE WHEN x.value->>'representation'='ref_only' THEN 3
 WHEN path.value='$.references' THEN 0
 WHEN path.value='$.employee_overflow' THEN CASE x.value->>'pin_tier'
   WHEN 'title' THEN 1 WHEN 'summary' THEN 2 ELSE 3 END
 WHEN x.value->>'representation'='title' THEN 1
 WHEN x.value->>'representation'='summary' THEN 2 ELSE 3 END)
 FROM events e, json_each('["$.references","$.employee_core","$.employee_overflow"]') path,
 json_each(CASE WHEN json_valid(e.payload) THEN e.payload ELSE '{}' END,path.value) x
 WHERE e.task_id=? AND e.type='memory_boundary' AND x.type='object'
 AND x.value->>'id'=v.id AND x.value->>'revision' IN (` + revisions + `)),0)
 ELSE 3 END ELSE 0 END`
}

// Task authorization, policy and immutable revisions share one read snapshot.
// A restricted prompt reference stays restricted even after a later opt-in.
func (s *Store) ResolveMemories(ctx context.Context, project, task string, refs []MemoryRef) ([]ResolvedMemory, error) {
	if project == "" || task == "" || len(refs) == 0 || len(refs) > MaxResolveRefs {
		return nil, ErrMemoryInput
	}
	resolved := make(map[MemoryRef]ResolvedMemory, len(refs))
	args := []any{}
	for _, ref := range refs {
		if !validMemoryRef(ref) {
			return nil, ErrMemoryInput
		}
		if _, seen := resolved[ref]; seen {
			continue
		}
		resolved[ref] = ResolvedMemory{MemoryRef: ref, State: "unavailable"}
		args = append(args, ref.ID, ref.Revision)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	t, err := memoryAudience(ctx, tx, project, task)
	if err != nil {
		return nil, err
	}
	args = append(args, scopeArgs(t.ProjectID, t.AssignedEmployeeID, t.ID)...)
	args = append(args, t.ProjectID, t.ProjectID, t.ID)
	rows, err := tx.QueryContext(ctx, `WITH requested(mid,rev) AS (VALUES (?,?)`+strings.Repeat(",(?,?)", len(resolved)-1)+`),
 visible AS (SELECT id,project_id,employee_id,scope,task_id,revision,verification,updated_at,source_task_id FROM memories WHERE `+taskMemoryScopeSQL+`)
 SELECT v.id,r.rev,v.project_id,v.employee_id,v.scope,v.task_id,v.revision,v.verification,v.updated_at,v.source_task_id,s.snapshot_json,
 COALESCE(a.assigned_employee_id,''),
 `+restrictedMemorySQL("r.rev")+`
 FROM requested r JOIN visible v ON v.id=r.mid JOIN memory_revisions s ON s.memory_id=v.id AND s.revision=r.rev
 LEFT JOIN tasks a ON a.id=v.source_task_id AND a.project_id=v.project_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var current, historical core.MemoryEntry
		var rev int
		var raw, author string
		var exposure int
		if err := rows.Scan(&current.ID, &rev, &current.ProjectID, &current.EmployeeID, &current.Scope, &current.TaskID, &current.Revision, &current.Verification, &current.UpdatedAt, &current.SourceTaskID, &raw, &author, &exposure); err != nil {
			return nil, err
		}
		if rev > current.Revision || !utf8.ValidString(raw) || json.Unmarshal([]byte(raw), &historical) != nil || historical.ID != current.ID || historical.Revision != rev || !sameMemoryOwner(&current, &historical) {
			continue
		}
		key := MemoryRef{current.ID, rev}
		if exposure == opaqueExposure || exposure == 1 && historical.PinTier != core.MemoryPinTitle || exposure == 2 && historical.PinTier != core.MemoryPinSummary {
			resolved[key] = ResolvedMemory{MemoryRef: key, State: "restricted"}
			continue
		}
		if !safeMemoryLabel(historical) {
			continue
		}
		state := "current"
		if inactiveMemory(&current) {
			state = "archived"
		} else if current.Verification != core.VerificationValidated && current.Verification != core.VerificationRecorded {
			continue
		} else if current.Revision != rev {
			state = "changed"
		}
		if historical.Source != "bot" || historical.SourceTaskID != current.SourceTaskID {
			author = ""
		}
		item := ResolvedMemory{MemoryRef: key, State: state, PinTier: &historical.PinTier, Scope: historical.Scope, Verification: historical.Verification, CurrentRevision: current.Revision, CurrentVerification: current.Verification}
		if exposure == 0 {
			item.Kind, item.UpdatedAt, item.AuthorEmployeeID = historical.Kind, &current.UpdatedAt, author
		}
		if exposure != 2 {
			item.Title = historical.Title
		}
		if exposure != 1 {
			item.Summary = &historical.Summary
			item.MemorySummaryView = labelSummaryView(historical)
		}
		resolved[key] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ResolvedMemory, 0, len(refs))
	for _, ref := range refs {
		out = append(out, resolved[ref])
	}
	return out, nil
}

// Titles may name APIs or paths. Kind remains a category, not a path.
func safeMemoryLabel(m core.MemoryEntry) bool {
	switch m.Verification {
	case core.VerificationRecorded, core.VerificationValidated, core.VerificationStale, core.VerificationRejected:
	default:
		return false
	}
	label := m.Title + m.Kind
	return strings.TrimSpace(m.Title) != "" && len(m.Title) <= 512 && len(m.Kind) <= 64 && !strings.ContainsAny(m.Kind, `/\`) && strings.IndexFunc(label, unicode.IsControl) < 0 && !memorySecret.MatchString(m.Kind) && runtimeMemoryTextSafe(&m)
}
