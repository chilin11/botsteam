package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"botsteam/internal/core"
)

const attachmentSchema = `
CREATE TABLE IF NOT EXISTS attachments (
 id TEXT PRIMARY KEY, project_id TEXT NOT NULL,
 conversation_id TEXT NOT NULL, channel TEXT NOT NULL, employee_id TEXT NOT NULL,
 name TEXT NOT NULL, mime_type TEXT NOT NULL, size INTEGER NOT NULL,
 kind TEXT NOT NULL, extracted_text TEXT NOT NULL, digest TEXT NOT NULL,
 task_id TEXT REFERENCES tasks(id) ON DELETE CASCADE, ordinal INTEGER NOT NULL DEFAULT 0,
 created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_attachments_task ON attachments(task_id,ordinal);
CREATE INDEX IF NOT EXISTS ix_attachments_draft ON attachments(project_id,task_id);
`

var ErrAttachmentNotFound = errors.New("attachment not found in this scope")
var ErrAttachmentBound = errors.New("sent attachments cannot be deleted or reused")

const attachmentColumns = `id,name,mime_type,size,kind`

func scanAttachment(row scanner) (core.Attachment, error) {
	var a core.Attachment
	err := row.Scan(&a.ID, &a.Name, &a.MIMEType, &a.Size, &a.Kind)
	return a, err
}

// Drafts are conservatively retained, not silently expired. Bound attachment
// retention follows task history. A project may retain at most 32 drafts; users
// can explicitly DELETE drafts to reclaim the budget.
func (s *Store) CreateAttachment(ctx context.Context, scope core.AttachmentScope, name string, data []byte) (*core.Attachment, error) {
	a, text, err := validateAttachment(name, data)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = validateAttachmentScope(ctx, s.db, scope); err != nil {
		return nil, err
	}
	var count int
	if err = s.db.QueryRowContext(ctx, `SELECT count(*) FROM attachments WHERE project_id=? AND task_id IS NULL`, scope.ProjectID).Scan(&count); err != nil {
		return nil, err
	}
	if count >= 32 {
		return nil, errors.New("project has 32 unsent attachments; delete unused drafts first")
	}
	var random [24]byte
	if _, err = rand.Read(random[:]); err != nil {
		return nil, err
	}
	a.ID = "att_" + hex.EncodeToString(random[:])
	root, err := s.attachmentRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err = writeAttachmentFile(root, a.ID, data); err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	_, err = s.db.ExecContext(ctx, `INSERT INTO attachments(id,project_id,conversation_id,channel,employee_id,name,mime_type,size,kind,extracted_text,digest,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, a.ID, scope.ProjectID, scope.ConversationID, scope.Channel, scope.EmployeeID, a.Name, a.MIMEType, a.Size, a.Kind, text, hex.EncodeToString(digest[:]), time.Now().UTC())
	if err != nil {
		_ = root.Remove(a.ID)
		return nil, err
	}
	return &a, nil
}

type attachmentQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func validateAttachmentScope(ctx context.Context, db attachmentQuerier, scope core.AttachmentScope) error {
	if scope.ProjectID == "" || (scope.Channel != core.ChannelProject && scope.Channel != core.ChannelDirect) {
		return ErrAttachmentNotFound
	}
	var p core.Project
	if err := db.QueryRowContext(ctx, `SELECT id,root_path,mode,default_employee_id FROM projects WHERE id=?`, scope.ProjectID).Scan(&p.ID, &p.RootPath, &p.Mode, &p.DefaultEmployeeID); err != nil {
		return ErrAttachmentNotFound
	}
	if core.IsDirectorylessProject(&p) && (scope.Channel != core.ChannelDirect || scope.EmployeeID != p.DefaultEmployeeID) {
		return ErrAttachmentNotFound
	}
	if scope.Channel == core.ChannelDirect {
		if scope.EmployeeID == "" || scope.ConversationID != "" {
			return ErrAttachmentNotFound
		}
		var id string
		if err := db.QueryRowContext(ctx, `SELECT id FROM employees WHERE id=?`, scope.EmployeeID).Scan(&id); err != nil {
			return ErrAttachmentNotFound
		}
	} else if scope.ConversationID != "" {
		var id string
		if err := db.QueryRowContext(ctx, `SELECT id FROM conversations WHERE id=? AND project_id=? AND archived=0`, scope.ConversationID, scope.ProjectID).Scan(&id); err != nil {
			return ErrAttachmentNotFound
		}
	}
	return nil
}

// Called inside task creation BEFORE bindConversationTx, preserving the caller's
// requested scope. No-conversation drafts create a fresh thread atomically.
func prepareTaskAttachmentsTx(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	t.Attachments = []core.Attachment{}
	if len(t.AttachmentIDs) == 0 {
		return nil
	}
	if len(t.AttachmentIDs) > core.MaxAttachments || t.ParentID != "" {
		return errors.New("at most four attachments are allowed on a root task")
	}
	scope := core.AttachmentScope{ProjectID: t.ProjectID, ConversationID: t.ConversationID, Channel: t.Channel, EmployeeID: t.AssignedEmployeeID}
	if err := validateAttachmentScope(ctx, tx, scope); err != nil {
		return err
	}
	seen := map[string]bool{}
	var imageBytes int64
	for _, id := range t.AttachmentIDs {
		if !validAttachmentID(id) || seen[id] {
			return errors.New("invalid or duplicate attachment ID")
		}
		seen[id] = true
		var p, c, ch, employee string
		var owner sql.NullString
		a, err := scanAttachment(tx.QueryRowContext(ctx, `SELECT `+attachmentColumns+` FROM attachments WHERE id=?`, id))
		if err != nil {
			return ErrAttachmentNotFound
		}
		if err = tx.QueryRowContext(ctx, `SELECT project_id,conversation_id,channel,employee_id,task_id FROM attachments WHERE id=?`, id).Scan(&p, &c, &ch, &employee, &owner); err != nil {
			return err
		}
		if owner.Valid {
			return ErrAttachmentBound
		}
		if p != scope.ProjectID || c != scope.ConversationID || ch != scope.Channel || ch == core.ChannelDirect && employee != scope.EmployeeID {
			return ErrAttachmentNotFound
		}
		if a.Kind == "image" {
			imageBytes += a.Size
		}
		t.Attachments = append(t.Attachments, a)
	}
	if imageBytes > core.MaxAttachmentImageBytes {
		return errors.New("combined images exceed 4 MiB Pi input budget; resize or send fewer images")
	}
	if t.Channel == core.ChannelProject && t.ConversationID == "" {
		id, err := newConversationTx(ctx, tx, t.ProjectID, "", core.TitleSourceDefault, time.Now().UTC())
		if err != nil {
			return err
		}
		t.ConversationID = id
	}
	return nil
}

func bindTaskAttachmentsTx(ctx context.Context, tx *sql.Tx, t *core.Task) error {
	for i, a := range t.Attachments {
		res, err := tx.ExecContext(ctx, `UPDATE attachments SET task_id=?,ordinal=?,conversation_id=? WHERE id=? AND task_id IS NULL`, t.ID, i, t.ConversationID, a.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrAttachmentBound
		}
	}
	return nil
}

func taskAttachmentsAt(ctx context.Context, db *sql.DB, taskID string) ([]core.Attachment, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+attachmentColumns+` FROM attachments WHERE task_id=? ORDER BY ordinal`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Attachment{}
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ReadAttachment authorizes sent files against CURRENT task ownership, so moving
// a directoryless conversation to a project moves attachment access with it.
func (s *Store) ReadAttachment(ctx context.Context, id, projectID string) (*core.Attachment, []byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !validAttachmentID(id) || projectID == "" {
		return nil, nil, ErrAttachmentNotFound
	}
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN a.task_id IS NULL THEN a.project_id ELSE t.project_id END FROM attachments a LEFT JOIN tasks t ON t.id=a.task_id WHERE a.id=?`, id).Scan(&owner); err != nil || owner != projectID {
		return nil, nil, ErrAttachmentNotFound
	}
	a, err := scanAttachment(s.db.QueryRowContext(ctx, `SELECT `+attachmentColumns+` FROM attachments WHERE id=?`, id))
	if err != nil {
		return nil, nil, err
	}
	data, err := s.readAttachmentBytes(ctx, a)
	return &a, data, err
}

func (s *Store) DeleteAttachment(ctx context.Context, id string, scope core.AttachmentScope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validAttachmentID(id) {
		return ErrAttachmentNotFound
	}
	var p, c, ch, employee string
	var task sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT project_id,conversation_id,channel,employee_id,task_id FROM attachments WHERE id=?`, id).Scan(&p, &c, &ch, &employee, &task); err != nil {
		return ErrAttachmentNotFound
	}
	if p != scope.ProjectID || c != scope.ConversationID || ch != scope.Channel || ch == core.ChannelDirect && employee != scope.EmployeeID {
		return ErrAttachmentNotFound
	}
	if task.Valid {
		return ErrAttachmentBound
	}
	root, err := s.attachmentRoot(ctx)
	if err != nil {
		return err
	}
	defer root.Close()
	// Delete the row first: a crash leaves an inaccessible private orphan, never a
	// committed task pointing at a deleted file. Creation/deletion share s.mu.
	if _, err = s.db.ExecContext(ctx, `DELETE FROM attachments WHERE id=? AND task_id IS NULL`, id); err != nil {
		return err
	}
	if err = root.Remove(id); err != nil {
		return fmt.Errorf("draft removed; private file cleanup failed")
	}
	return nil
}

// AttachmentInputs is internal-only: text and image bytes never enter events.
type AttachmentInput struct {
	Metadata core.Attachment
	Text     string
	Data     []byte
}

func (s *Store) TaskAttachmentInputs(ctx context.Context, taskID string) ([]AttachmentInput, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	list, err := taskAttachmentsAt(ctx, s.db, taskID)
	if err != nil {
		return nil, err
	}
	inputs := make([]AttachmentInput, 0, len(list))
	for _, a := range list {
		var text string
		if err = s.db.QueryRowContext(ctx, `SELECT extracted_text FROM attachments WHERE id=?`, a.ID).Scan(&text); err != nil {
			return nil, err
		}
		data, err := s.readAttachmentBytes(ctx, a)
		if err != nil {
			return nil, err
		}
		input := AttachmentInput{Metadata: a, Text: text}
		if a.Kind == "image" {
			input.Data = data
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}
