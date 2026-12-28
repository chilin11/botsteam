package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/readbatch"
)

// FileObservation is a post-tool observation, not a CAS receipt for restoration.
type FileObservation struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Type   string `json:"type"`
	SHA256 string `json:"raw_sha256,omitempty"`
}

type DeliveryVersion struct {
	HandoffRevision int                  `json:"handoff_revision"`
	EffectScope     string               `json:"effect_scope"`
	PathsComplete   bool                 `json:"observed_paths_complete"`
	Source          string               `json:"source"`
	Workspace       string               `json:"workspace_digest,omitempty"`
	Files           []FileObservation    `json:"files,omitempty"`
	CitedReads      []readbatch.FileSpec `json:"cited_reads,omitempty"`
}

func (s *Store) FinalizeDelivery(ctx context.Context, taskID, runID string, status core.TaskStatus, runStatus core.RunStatus, summary, errMsg string, h *core.HandoffContract, reply string, failure *core.PiFailure, version DeliveryVersion) error {
	return s.finalizeTask(ctx, taskID, runID, status, runStatus, summary, errMsg, h, reply, failure, nil, "", &version)
}

func saveDeliveryVersion(ctx context.Context, tx *sql.Tx, taskID, runID string, v DeliveryVersion, now time.Time) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO events(task_id,run_id,type,payload,created_at) VALUES(?,?,'delivery_version',?,?)`, taskID, runID, string(payload), now); err != nil {
		return err
	}
	if v.HandoffRevision > 0 && runID != "" {
		if err := BindVerificationRevision(ctx, tx, taskID, runID, v.HandoffRevision); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ChildDeliveryVersions(ctx context.Context, parentID string) (map[string]DeliveryVersion, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,e.payload FROM tasks t JOIN events e ON e.task_id=t.id AND e.type='delivery_version' WHERE t.parent_id=? ORDER BY e.id`, parentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]DeliveryVersion{}
	for rows.Next() {
		var id string
		var raw []byte
		var v DeliveryVersion
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}
