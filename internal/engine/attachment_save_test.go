package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

func attachmentEngine(t *testing.T) (*Engine, *store.Store, *core.Project) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := NewEngine(db, Options{PiPath: "/nonexistent/offline-pi"})
	t.Cleanup(func() { e.Close(ctx) })
	p, _ := db.GetProject(ctx, "proj_botsteam")
	return e, db, p
}

func sentTask(t *testing.T, db *store.Store, p *core.Project, files map[string][]byte, order ...string) *core.Task {
	t.Helper()
	ctx := context.Background()
	conv, err := db.CreateConversation(ctx, p.ID, "uploads")
	if err != nil {
		t.Fatal(err)
	}
	scope := core.AttachmentScope{ProjectID: p.ID, ConversationID: conv.ID, Channel: core.ChannelProject}
	task := &core.Task{ID: core.NewID("task"), ProjectID: p.ID, ConversationID: conv.ID, Title: "use files", AssignedEmployeeID: "bot_frontend", Channel: core.ChannelProject, Mode: core.ModeDirect}
	for _, name := range order {
		a, err := db.CreateAttachment(ctx, scope, name, files[name])
		if err != nil {
			t.Fatal(err)
		}
		task.AttachmentIDs = append(task.AttachmentIDs, a.ID)
	}
	if err = db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	return task
}

// Attachments become ordinary project files: any type, the user's name (with
// " (2)" when taken), recorded once, and excluded from git status.
func TestSaveTaskAttachmentsIntoLocalProject(t *testing.T) {
	e, db, p := attachmentEngine(t)
	ctx := context.Background()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte("# local"), 0o644)
	archive := bytes.Repeat([]byte{0x50, 0x4b, 3, 4, 0}, 4000)
	task := sentTask(t, db, p, map[string][]byte{"build.zip": archive, "notes.md": []byte("# hi")}, "build.zip", "notes.md")
	dir := filepath.Join(root, core.AttachmentUploadDir, task.ConversationID)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "notes.md"), []byte("user's own file"), 0o644)
	j := &job{taskID: task.ID, ctx: ctx}
	if failed := e.saveTaskAttachments(j, task, p, root); len(failed) != 0 {
		t.Fatalf("save failed: %v", failed)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "build.zip")); !bytes.Equal(got, archive) {
		t.Fatal("archive copy differs")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "notes (2).md")); string(got) != "# hi" {
		t.Fatalf("collision copy %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "notes.md")); string(got) != "user's own file" {
		t.Fatal("existing project file was replaced")
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(filepath.Join(dir, "build.zip")); info.Mode().Perm() != 0o644 {
			t.Fatalf("mode %v", info.Mode())
		}
	}
	exclude, _ := os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if string(exclude) != "# local\n/.botsteam-uploads/\n" {
		t.Fatalf("exclude %q", exclude)
	}
	stored, _ := db.GetTask(ctx, task.ID)
	want := core.AttachmentUploadDir + "/" + task.ConversationID + "/"
	if stored.Attachments[0].WorkspacePath != want+"build.zip" || stored.Attachments[1].WorkspacePath != want+"notes (2).md" {
		t.Fatalf("paths %+v", stored.Attachments)
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".botsteam-upload-") {
			t.Fatalf("temporary file left: %s", entry.Name())
		}
	}
	// A recovered attempt reuses the recorded copies instead of adding more.
	if failed := e.saveTaskAttachments(j, task, p, root); len(failed) != 0 {
		t.Fatal(failed)
	}
	if entries2, _ := os.ReadDir(dir); len(entries2) != len(entries) {
		t.Fatalf("second attempt copied again: %d -> %d", len(entries), len(entries2))
	}
	exclude, _ = os.ReadFile(filepath.Join(root, ".git", "info", "exclude"))
	if strings.Count(string(exclude), "/.botsteam-uploads/") != 1 {
		t.Fatalf("exclude duplicated: %q", exclude)
	}
}

func TestSaveTaskAttachmentsReportsMissingFolder(t *testing.T) {
	e, db, p := attachmentEngine(t)
	task := sentTask(t, db, p, map[string][]byte{"a.bin": {1}}, "a.bin")
	j := &job{taskID: task.ID, ctx: context.Background(), missingRoot: "/gone"}
	failed := e.saveTaskAttachments(j, task, p, t.TempDir())
	if len(failed) != 1 || !strings.Contains(failed[task.Attachments[0].ID], "missing") {
		t.Fatalf("%v", failed)
	}
}

// helperWorkspace is the real helper-side file executor, as the SSH helper runs it.
type helperWorkspace struct{ *remotessh.FileWorkspace }

func (h helperWorkspace) GitHead(context.Context, string) (remotessh.GitBaseline, error) {
	return remotessh.GitBaseline{}, nil
}

// The SSH path streams chunks to the helper executor: the remote copy is exact,
// collisions are renamed, and .git/info/exclude is updated on the remote side.
func TestRemoteAttachmentSaverUsesHelperExecutor(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("helper file executor is POSIX only")
	}
	e, db, p := attachmentEngine(t)
	ctx := context.Background()
	root := evalSymlinks(t, t.TempDir())
	os.MkdirAll(filepath.Join(root, ".git"), 0o755)
	fw, err := remotessh.OpenFileWorkspace(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer fw.Close()
	ws := helperWorkspace{fw}
	data := bytes.Repeat([]byte{9, 0, 0xff}, remotessh.MaxChunkBytes) // 3 chunks
	task := sentTask(t, db, p, map[string][]byte{"model.bin": data}, "model.bin")
	saver := &remoteAttachmentSaver{io: ws, writer: ws}
	saver.exclude(ctx)
	dir := core.AttachmentUploadDir + "/" + task.ConversationID
	first, err := e.saveAttachment(ctx, saver, task.ID, dir, task.Attachments[0])
	if err != nil || first != dir+"/model.bin" {
		t.Fatalf("%q %v", first, err)
	}
	second, err := e.saveAttachment(ctx, saver, task.ID, dir, task.Attachments[0])
	if err != nil || second != dir+"/model (2).bin" {
		t.Fatalf("%q %v", second, err)
	}
	for _, name := range []string{first, second} {
		if got, _ := os.ReadFile(filepath.Join(root, name)); !bytes.Equal(got, data) {
			t.Fatalf("%s differs", name)
		}
	}
	if exclude, _ := os.ReadFile(filepath.Join(root, ".git", "info", "exclude")); string(exclude) != "/.botsteam-uploads/\n" {
		t.Fatalf("remote exclude %q", exclude)
	}
}

func TestFreeAttachmentName(t *testing.T) {
	taken := map[string]bool{"a.tar.gz": true, "a.tar (2).gz": true, ".env": true}
	for name, want := range map[string]string{"a.tar.gz": "a.tar (3).gz", ".env": ".env (2)", "new.txt": "new.txt"} {
		if got := freeAttachmentName(name, taken); got != want {
			t.Fatalf("%s -> %s, want %s", name, got, want)
		}
	}
}
