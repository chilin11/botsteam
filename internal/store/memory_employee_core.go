package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"unicode/utf8"

	"botsteam/internal/core"
	"github.com/mattn/go-sqlite3"
)

// Internal candidates, never a prompt DTO. The owner and tier are needed for
// the engine's independent authorization and slot checks even on opaque refs.
type EmployeeCoreSnapshot struct {
	Policy MemoryPolicy
	Items  []EmployeeCoreRow
}
type EmployeeCoreRow struct {
	MemoryRef
	EmployeeID     string             `json:"-"`
	PinTier        core.MemoryPinTier `json:"-"`
	CrossProject   bool               `json:"-"`
	Representation string             `json:"representation"`
	Title          string             `json:"title,omitempty"`
	core.MemorySummaryView
	Verification   core.VerificationStatus `json:"verification,omitempty"`
	FreshnessInput core.MemoryEntry        `json:"-"`
}

const employeePinsSQL = `verification IN ('recorded','validated') AND pin_tier<>'' AND pin_tier IN ('summary','title')`
const employeePinOrder = ` ORDER BY pin_tier='summary' DESC,created_at,id`

// Keep the credential predicate inside the SELECT so even the temporary
// directory scan cannot materialize bodies, evidence or aliases. Register on
// the actual pooled connection, once per connection (including after reopen).
func (s *Store) memoryProjectionConn(ctx context.Context) (*sql.Conn, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var registered bool
	err = conn.QueryRowContext(ctx, `SELECT count(*)=3 FROM pragma_function_list WHERE name IN ('bt_memory_safe','bt_memory_excerpt','bt_memory_ref')`).Scan(&registered)
	if err == nil && !registered {
		err = conn.Raw(func(raw any) error {
			db, ok := raw.(*sqlite3.SQLiteConn)
			if !ok {
				return ErrMemoryDenied
			}
			if err := db.RegisterFunc("bt_memory_ref", func(id string, revision int) bool {
				return validMemoryRef(MemoryRef{id, revision}) && !memorySecret.MatchString(id)
			}, true); err != nil {
				return err
			}
			if err := db.RegisterFunc("bt_memory_excerpt", func(body string) string {
				text, _ := EffectiveMemorySummary(core.MemoryEntry{Content: body})
				return text
			}, true); err != nil {
				return err
			}
			return db.RegisterFunc("bt_memory_safe", func(title, kind, verification, body, summary, evidence, aliases string) bool {
				m := core.MemoryEntry{Title: title, Kind: kind, Verification: core.VerificationStatus(verification), Content: body, Summary: summary, Evidence: evidence}
				return utf8.ValidString(aliases) && json.Unmarshal([]byte(aliases), &m.Aliases) == nil && safeMemoryLabel(m)
			}, true)
		})
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

// The last two parameters are the receiving policy and the directory flag.
// CASE short-circuits on ref_only, including the safety predicate: there is no
// text to validate and no reason to read private fields for an opaque ID.
const runtimeProjectionSQL = `WITH permitted AS (
 SELECT *,scope='employee' AND project_id<>'' AND project_id<>? AS external
 FROM memories WHERE `
const runtimeFieldsSQL = `), gated AS (
 SELECT *,external AND ?<>'summary' AS opaque, ? AS directory FROM permitted)
 SELECT id,revision,external,opaque,pin_tier,
 CASE WHEN NOT opaque THEN verification ELSE '' END,
 CASE WHEN NOT opaque AND directory THEN scope ELSE '' END,
 CASE WHEN NOT opaque AND directory THEN kind ELSE '' END,
 CASE WHEN NOT opaque AND (directory OR NOT external OR pin_tier='title') THEN title ELSE '' END,
 CASE WHEN directory OR opaque THEN '' WHEN NOT external THEN content
      WHEN pin_tier='summary' AND trim(summary)='' THEN bt_memory_excerpt(content) ELSE '' END,
 CASE WHEN NOT directory AND NOT opaque AND (NOT external OR pin_tier='summary') THEN summary ELSE '' END,
 CASE WHEN NOT external AND NOT directory THEN project_id ELSE '' END,
 updated_at FROM gated WHERE bt_memory_ref(id,revision) AND
 CASE WHEN opaque THEN 1 ELSE bt_memory_safe(title,kind,verification,content,summary,evidence,aliases_json) END`

type runtimeProjection struct {
	core.MemoryEntry
	cross, opaque bool
}

func scanRuntimeProjection(rows *sql.Rows) (*runtimeProjection, error) {
	var r runtimeProjection
	if err := rows.Scan(&r.ID, &r.Revision, &r.cross, &r.opaque, &r.PinTier, &r.Verification, &r.Scope, &r.Kind, &r.Title, &r.Content, &r.Summary, &r.ProjectID, &r.UpdatedAt); err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) EmployeeCoreForTask(ctx context.Context, projectID, employeeID, taskID string) (EmployeeCoreSnapshot, error) {
	var out EmployeeCoreSnapshot
	s.mu.RLock()
	defer s.mu.RUnlock()
	conn, err := s.memoryProjectionConn(ctx)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out.Policy, err = taskMemoryPolicy(ctx, tx, projectID, employeeID, taskID)
	if err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, runtimeProjectionSQL+experienceSQL+` AND `+employeePinsSQL+runtimeFieldsSQL+employeePinOrder, projectID, employeeID, projectID, projectID, out.Policy.CrossProject, false)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRuntimeProjection(rows)
		if err != nil {
			return EmployeeCoreSnapshot{}, err
		}
		item := EmployeeCoreRow{MemoryRef: MemoryRef{r.ID, r.Revision}, EmployeeID: employeeID, PinTier: r.PinTier, CrossProject: r.cross, Representation: MemoryRefOnly}
		if !r.opaque {
			item.Verification = r.Verification
			item.Representation = string(r.PinTier)
			if !r.cross || r.PinTier == core.MemoryPinTitle {
				item.Title = r.Title
			}
			if r.PinTier == core.MemoryPinSummary {
				item.MemorySummaryView = summaryView(r.MemoryEntry)
			}
			// Cross-project checks are age only. Never pass foreign paths to the engine.
			item.FreshnessInput = core.MemoryEntry{Verification: r.Verification, UpdatedAt: r.UpdatedAt}
			if !r.cross && r.ProjectID == projectID {
				item.FreshnessInput.ProjectID = projectID
				item.FreshnessInput.Title, item.FreshnessInput.Content, item.FreshnessInput.Summary = r.Title, r.Content, r.Summary
			}
		}
		out.Items = append(out.Items, item)
	}
	if err := rows.Err(); err != nil {
		return EmployeeCoreSnapshot{}, err
	}
	return out, nil
}
