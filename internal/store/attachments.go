package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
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
 created_at DATETIME NOT NULL, workspace_path TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS ix_attachments_task ON attachments(task_id,ordinal);
CREATE INDEX IF NOT EXISTS ix_attachments_draft ON attachments(project_id,task_id);
`

var ErrAttachmentNotFound = errors.New("attachment not found in this scope")
var ErrAttachmentBound = errors.New("sent attachments cannot be deleted or reused")

const attachmentColumns = `id,name,mime_type,size,kind,workspace_path`

func scanAttachment(row scanner) (core.Attachment, error) {
	var a core.Attachment
	err := row.Scan(&a.ID, &a.Name, &a.MIMEType, &a.Size, &a.Kind, &a.WorkspacePath)
	return a, err
}

// migrateAttachmentWorkspacePath adds the workspace copy column to databases
// created before attachments were saved into projects. Existing rows keep ”.
func migrateAttachmentWorkspacePath(tx *sql.Tx) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM pragma_table_info('attachments') WHERE name='workspace_path'`).Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := tx.Exec(`ALTER TABLE attachments ADD COLUMN workspace_path TEXT NOT NULL DEFAULT ''`)
	return err
}

// Drafts are conservatively retained, not silently expired. Bound attachment
// retention follows task history. A project may retain at most 32 drafts; users
// can explicitly DELETE drafts to reclaim the budget.
func (s *Store) CreateAttachment(ctx context.Context, scope core.AttachmentScope, name string, data []byte) (*core.Attachment, error) {
	return s.CreateAttachmentFrom(ctx, scope, name, bytes.NewReader(data))
}

// CreateAttachmentFrom streams one upload (any type, at most 100 MiB) to
// private storage. The store lock is held only for the scope check and the
// final insert, never while the body is still arriving.
func (s *Store) CreateAttachmentFrom(ctx context.Context, scope core.AttachmentScope, name string, body io.Reader) (*core.Attachment, error) {
	if !validAttachmentName(name) {
		return nil, errors.New("attachment name must be a plain filename of at most 255 UTF-8 bytes")
	}
	admit := func() error {
		if err := validateAttachmentScope(ctx, s.db, scope); err != nil {
			return err
		}
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM attachments WHERE project_id=? AND task_id IS NULL`, scope.ProjectID).Scan(&count); err != nil {
			return err
		}
		if count >= 32 {
			return errors.New("project has 32 unsent attachments; delete unused drafts first")
		}
		return nil
	}
	s.mu.RLock()
	err := admit()
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	var random [24]byte
	if _, err = rand.Read(random[:]); err != nil {
		return nil, err
	}
	id := "att_" + hex.EncodeToString(random[:])
	root, err := s.attachmentRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	size, digest, err := writeAttachmentStream(root, id, body)
	if err != nil {
		return nil, err
	}
	var data []byte
	if size <= core.MaxAttachmentInlineBytes {
		if data, err = root.ReadFile(id); err != nil || int64(len(data)) != size {
			_ = root.Remove(id)
			return nil, errors.New("private attachment read failed")
		}
	}
	a, text := classifyAttachment(name, size, data)
	a.ID = id
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = admit(); err == nil {
		_, err = s.db.ExecContext(ctx, `INSERT INTO attachments(id,project_id,conversation_id,channel,employee_id,name,mime_type,size,kind,extracted_text,digest,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, a.ID, scope.ProjectID, scope.ConversationID, scope.Channel, scope.EmployeeID, a.Name, a.MIMEType, a.Size, a.Kind, text, digest, time.Now().UTC())
	}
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
	if core.IsDirectorylessProject(&p) && (scope.EmployeeID != p.DefaultEmployeeID || scope.Channel != core.ChannelDirect && !directorylessForkScope(ctx, db, scope.ProjectID, scope.ConversationID, scope.EmployeeID)) {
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
// It loads small attachments only; OpenAttachment streams any size.
func (s *Store) ReadAttachment(ctx context.Context, id, projectID string) (*core.Attachment, []byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, err := s.ownedAttachment(ctx, id, projectID)
	if err != nil {
		return nil, nil, err
	}
	data, err := s.readAttachmentBytes(ctx, *a)
	return a, data, err
}

// OpenAttachment returns the private file for streaming a download.
func (s *Store) OpenAttachment(ctx context.Context, id, projectID string) (*core.Attachment, *os.File, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, err := s.ownedAttachment(ctx, id, projectID)
	if err != nil {
		return nil, nil, err
	}
	f, _, err := s.openAttachmentFile(ctx, *a)
	return a, f, err
}

func (s *Store) ownedAttachment(ctx context.Context, id, projectID string) (*core.Attachment, error) {
	if !validAttachmentID(id) || projectID == "" {
		return nil, ErrAttachmentNotFound
	}
	var owner string
	if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN a.task_id IS NULL THEN a.project_id ELSE t.project_id END FROM attachments a LEFT JOIN tasks t ON t.id=a.task_id WHERE a.id=?`, id).Scan(&owner); err != nil || owner != projectID {
		return nil, ErrAttachmentNotFound
	}
	a, err := scanAttachment(s.db.QueryRowContext(ctx, `SELECT `+attachmentColumns+` FROM attachments WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	return &a, nil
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
		var data []byte
		if a.Kind != "file" { // opaque files reach the Bot only as workspace copies
			if data, err = s.readAttachmentBytes(ctx, a); err != nil {
				return nil, err
			}
		}
		input := AttachmentInput{Metadata: a, Text: text}
		if a.Kind == "image" {
			input.Data = data
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}

// AttachmentReader streams one sent attachment of taskID for copying into the
// project workspace. Close reports a digest mismatch detected at EOF.
func (s *Store) AttachmentReader(ctx context.Context, taskID string, a core.Attachment) (io.ReadCloser, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var owner sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT task_id FROM attachments WHERE id=?`, a.ID).Scan(&owner); err != nil || !owner.Valid || owner.String != taskID {
		return nil, ErrAttachmentNotFound
	}
	f, digest, err := s.openAttachmentFile(ctx, a)
	if err != nil {
		return nil, err
	}
	return &verifiedReader{f: f, hash: sha256.New(), want: digest, size: a.Size}, nil
}

type verifiedReader struct {
	f    *os.File
	hash hash.Hash
	want string
	size int64
	read int64
}

// Read returns an error instead of a clean EOF when the bytes read do not
// match the recorded size and SHA-256, so a copy never publishes them.
func (r *verifiedReader) Read(p []byte) (int, error) {
	n, err := r.f.Read(p)
	r.read += int64(n)
	r.hash.Write(p[:n])
	if errors.Is(err, io.EOF) && (r.read != r.size || hex.EncodeToString(r.hash.Sum(nil)) != r.want) {
		return n, errors.New("private attachment integrity check failed")
	}
	return n, err
}
func (r *verifiedReader) Close() error { return r.f.Close() }

// SetAttachmentWorkspacePath records where a sent attachment was copied in the
// project, so later turns and the UI reuse it instead of copying again.
func (s *Store) SetAttachmentWorkspacePath(ctx context.Context, taskID, id, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE attachments SET workspace_path=? WHERE id=? AND task_id=?`, path, id, taskID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrAttachmentNotFound
	}
	return nil
}
