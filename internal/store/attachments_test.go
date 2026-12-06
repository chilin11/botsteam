package store

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/core"
)

func attachmentStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}
func attachmentTask(ids ...string) *core.Task {
	return &core.Task{ID: core.NewID("task"), ProjectID: "proj_botsteam", Title: "Read attachment", AssignedEmployeeID: "bot_frontend", Channel: core.ChannelProject, Mode: core.ModeDirect, AttachmentIDs: ids}
}
func TestAttachmentTransactionAndScope(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := context.Background()
	scope := core.AttachmentScope{ProjectID: "proj_botsteam", Channel: core.ChannelProject}
	old, err := s.CreateConversation(ctx, scope.ProjectID, "old")
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.CreateAttachment(ctx, scope, "note.txt", []byte("PRIVATE COMPLETE TEXT"))
	if err != nil {
		t.Fatal(err)
	}
	wrong := attachmentTask(a.ID)
	wrong.ConversationID = old.ID
	if err = s.CreateTask(ctx, wrong); !errors.Is(err, ErrAttachmentNotFound) {
		t.Fatalf("cross conversation: %v", err)
	}
	if got, _ := s.GetTask(ctx, wrong.ID); got != nil {
		t.Fatal("failed transaction left task")
	}
	failed := attachmentTask(a.ID)
	failed.Loop = &core.LoopConfig{MaxRounds: 0}
	if err = s.CreateTask(ctx, failed); err == nil {
		t.Fatal("expected late transaction failure")
	}
	var taskID any
	if err = s.db.QueryRow(`SELECT task_id FROM attachments WHERE id=?`, a.ID).Scan(&taskID); err != nil || taskID != nil {
		t.Fatalf("failed transaction bound attachment: %v %v", taskID, err)
	}
	task := attachmentTask(a.ID)
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if task.ConversationID == "" || task.ConversationID == old.ID {
		t.Fatal("no-conversation draft must create a new thread")
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil || len(got.Attachments) != 1 || got.Attachments[0].ID != a.ID {
		t.Fatalf("history metadata: %+v %v", got, err)
	}
	inputs, err := s.TaskAttachmentInputs(ctx, task.ID)
	if err != nil || len(inputs) != 1 || inputs[0].Text != "PRIVATE COMPLETE TEXT" {
		t.Fatalf("complete input: %+v %v", inputs, err)
	}
	scope.ConversationID = task.ConversationID
	if err = s.DeleteAttachment(ctx, a.ID, scope); !errors.Is(err, ErrAttachmentBound) {
		t.Fatalf("delete sent: %v", err)
	}
	again := attachmentTask(a.ID)
	again.ConversationID = task.ConversationID
	if err = s.CreateTask(ctx, again); !errors.Is(err, ErrAttachmentBound) {
		t.Fatalf("reuse: %v", err)
	}
	// Current task ownership, not original upload project, authorizes downloads.
	if _, err = s.db.Exec(`INSERT INTO projects(id,name,root_path,mode,leader_employee_id,default_employee_id,created_at,updated_at) SELECT 'moved',name,root_path,mode,leader_employee_id,default_employee_id,created_at,updated_at FROM projects WHERE id='proj_botsteam'`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`UPDATE tasks SET project_id='moved' WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ReadAttachment(ctx, a.ID, "proj_botsteam"); !errors.Is(err, ErrAttachmentNotFound) {
		t.Fatalf("old scope still readable: %v", err)
	}
	if _, data, err := s.ReadAttachment(ctx, a.ID, "moved"); err != nil || string(data) != "PRIVATE COMPLETE TEXT" {
		t.Fatalf("moved download: %v", err)
	}
}

func TestAttachmentValidationAndPrivateFiles(t *testing.T) {
	s, path := attachmentStore(t)
	ctx := context.Background()
	scope := core.AttachmentScope{ProjectID: "proj_botsteam", Channel: core.ChannelDirect, EmployeeID: "bot_frontend"}
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"../escape.txt", []byte("text")}, {"a/b.txt", []byte("text")}, {"..", []byte("x")}, {"trailing.", []byte("x")}, {"empty.bin", nil},
	} {
		if _, err := s.CreateAttachment(ctx, scope, tc.name, tc.body); err == nil {
			t.Fatalf("accepted %s", tc.name)
		}
	}
	// Any other file is accepted. Content that is not a valid, small known
	// format is opaque ("file"): never inlined, served only as a download.
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"evil.pdf", []byte("%PDF-1.7")}, {"tool.exe", []byte("MZ")}, {"fake.png", []byte("<html>bad</html>")}, {"binary.txt", []byte{0, 1, 2}}, {"huge.txt", bytes.Repeat([]byte("x"), core.MaxAttachmentTextBytes+1)},
	} {
		a, err := s.CreateAttachment(ctx, scope, tc.name, tc.body)
		if err != nil || a.Kind != "file" || a.MIMEType != "application/octet-stream" {
			t.Fatalf("%s: %+v %v", tc.name, a, err)
		}
		if err = s.DeleteAttachment(ctx, a.ID, scope); err != nil {
			t.Fatal(err)
		}
	}
	a, err := s.CreateAttachment(ctx, scope, "safe.txt", []byte("safe"))
	if err != nil {
		t.Fatal(err)
	}
	dir := path + ".attachments"
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0700) {
		t.Fatalf("directory permissions: %v", err)
	}
	info, err = os.Stat(filepath.Join(dir, a.ID))
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("file permissions: %v", err)
	}
	task := attachmentTask(a.ID)
	task.Channel = core.ChannelDirect
	task.AssignedEmployeeID = "bot_leader"
	if err = s.CreateTask(ctx, task); !errors.Is(err, ErrAttachmentNotFound) {
		t.Fatalf("other direct bot: %v", err)
	}
	task = attachmentTask(a.ID, a.ID)
	task.Channel = core.ChannelDirect
	if err = s.CreateTask(ctx, task); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, _, err = s.ReadAttachment(ctx, "../state.db", scope.ProjectID); err == nil {
		t.Fatal("traversal accepted")
	}
	if err = os.Remove(filepath.Join(dir, a.ID)); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(path, filepath.Join(dir, a.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ReadAttachment(ctx, a.ID, scope.ProjectID); err == nil {
		t.Fatal("symlink read accepted")
	}
	if err = s.DeleteAttachment(ctx, a.ID, scope); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal("deleting symlink damaged target")
	}
}

func TestAttachmentImagesAndOfficeExtraction(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	a, text, err := validateAttachment("tiny.png", picture.Bytes())
	if err != nil || a.Kind != "image" || text != "" {
		t.Fatalf("PNG: %+v %v", a, err)
	}
	var doc bytes.Buffer
	z := zip.NewWriter(&doc)
	part, _ := z.Create("word/document.xml")
	part.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>UNIQUE OFFICE TEXT</w:t></w:r></w:p></w:body></w:document>`))
	z.Close()
	a, text, err = validateAttachment("report.docx", doc.Bytes())
	if err != nil || a.Kind != "document" || !strings.Contains(text, "UNIQUE OFFICE TEXT") {
		t.Fatalf("DOCX: %s %v", text, err)
	}
	s, _ := attachmentStore(t)
	ctx := context.Background()
	scope := core.AttachmentScope{ProjectID: "proj_botsteam", Channel: core.ChannelProject}
	var ids []string
	for range 5 {
		a, err := s.CreateAttachment(ctx, scope, "tiny.png", picture.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	if err = s.CreateTask(ctx, attachmentTask(ids...)); err == nil {
		t.Fatal("five attachments accepted")
	}
	// Enforce combined image budget inside the task transaction as well.
	for _, id := range ids[:2] {
		if _, err = s.db.Exec(`UPDATE attachments SET size=? WHERE id=?`, core.MaxAttachmentImageBytes, id); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.CreateTask(ctx, attachmentTask(ids[:2]...)); err == nil {
		t.Fatal("combined image budget bypassed")
	}
}

// A large opaque file streams to private storage, is never loaded as a prompt
// input, and its workspace copy is read back with its digest verified.
func TestLargeOpaqueAttachmentStreamsAndVerifies(t *testing.T) {
	s, path := attachmentStore(t)
	ctx := context.Background()
	scope := core.AttachmentScope{ProjectID: "proj_botsteam", Channel: core.ChannelDirect, EmployeeID: "bot_frontend"}
	data := bytes.Repeat([]byte{0, 1, 2, 0xff, 'z'}, (core.MaxAttachmentInlineBytes+4096)/5)
	a, err := s.CreateAttachmentFrom(ctx, scope, "bundle.zip", bytes.NewReader(data))
	if err != nil || a.Kind != "file" || a.Size != int64(len(data)) {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err = s.CreateAttachmentFrom(ctx, scope, "too-big.bin", io.LimitReader(zeroReader{}, core.MaxAttachmentBytes+1)); err == nil {
		t.Fatal("accepted a file over 100 MiB")
	}
	entries, _ := os.ReadDir(path + ".attachments")
	if len(entries) != 1 {
		t.Fatalf("rejected upload left %d private files", len(entries))
	}
	task := attachmentTask(a.ID)
	task.Channel = core.ChannelDirect
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	inputs, err := s.TaskAttachmentInputs(ctx, task.ID)
	if err != nil || len(inputs) != 1 || inputs[0].Data != nil || inputs[0].Text != "" {
		t.Fatalf("opaque file entered the prompt inputs: %v %v", len(inputs), err)
	}
	reader, err := s.AttachmentReader(ctx, task.ID, *a)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("workspace copy source differs: %v", err)
	}
	if _, err = s.AttachmentReader(ctx, "task_other", *a); err == nil {
		t.Fatal("reader for another task")
	}
	// Tampered private bytes must fail the copy instead of reaching the project.
	file := filepath.Join(path+".attachments", a.ID)
	tampered := append([]byte(nil), data...)
	tampered[10] ^= 1
	if err = os.WriteFile(file, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	reader, _ = s.AttachmentReader(ctx, task.ID, *a)
	if _, err = io.ReadAll(reader); err == nil {
		t.Fatal("tampered attachment copied without error")
	}
	reader.Close()
	if err = s.SetAttachmentWorkspacePath(ctx, task.ID, a.ID, ".botsteam-uploads/direct-bot_frontend/bundle.zip"); err != nil {
		t.Fatal(err)
	}
	stored, _ := s.GetTask(ctx, task.ID)
	if len(stored.Attachments) != 1 || stored.Attachments[0].WorkspacePath != ".botsteam-uploads/direct-bot_frontend/bundle.zip" {
		t.Fatalf("workspace path not recorded: %+v", stored.Attachments)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestAttachmentWorkspacePathMigratesOldDatabase(t *testing.T) {
	s, _ := attachmentStore(t)
	ctx := context.Background()
	scope := core.AttachmentScope{ProjectID: "proj_botsteam", Channel: core.ChannelDirect, EmployeeID: "bot_frontend"}
	old, err := s.CreateAttachment(ctx, scope, "old.txt", []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`ALTER TABLE attachments DROP COLUMN workspace_path`); err != nil {
		t.Fatal(err)
	}
	if err = s.migrateV2(); err != nil {
		t.Fatal(err)
	}
	task := attachmentTask(old.ID)
	task.Channel = core.ChannelDirect
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil || len(got.Attachments) != 1 || got.Attachments[0].WorkspacePath != "" || got.Attachments[0].Name != "old.txt" {
		t.Fatalf("%+v %v", got, err)
	}
}
