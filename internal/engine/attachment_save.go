package engine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/remotessh"
)

// saveTaskAttachments copies the turn's attachments into the project workspace
// at .botsteam-uploads/<chat>/<name> before the first prompt, locally or over
// SSH, so the Bot can use them with its normal tools wherever it runs. A copy
// is made once per attachment (its path is recorded) and never replaces an
// existing file. Failures do not fail the turn: they are returned by
// attachment ID and stated in the prompt.
func (e *Engine) saveTaskAttachments(j *job, t *core.Task, p *core.Project, root string) map[string]string {
	ctx := j.ctx
	current, err := e.store.GetTask(ctx, t.ID)
	if err != nil || current == nil {
		return nil
	}
	var pending []core.Attachment
	for _, a := range current.Attachments {
		if a.WorkspacePath == "" {
			pending = append(pending, a)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	failed := map[string]string{}
	failAll := func(reason string) map[string]string {
		for _, a := range pending {
			failed[a.ID] = reason
		}
		return failed
	}
	if j.missingRoot != "" {
		return failAll("the project folder is missing")
	}
	e.setPhase(j, "saving_attachments")
	defer e.setPhase(j, "running")
	dir := core.AttachmentUploadDir + "/" + attachmentChatFolder(t)
	// A directoryless chat runs in a temporary folder removed after the Run,
	// so its copies are made for every attempt and never recorded.
	persist := !core.IsDirectorylessProject(p)
	var saver attachmentSaver
	if remoteProject(p) {
		ws, err := e.remoteWorkspace(ctx, p)
		if err != nil {
			return failAll("SSH workspace unavailable: " + err.Error())
		}
		defer ws.Close()
		writer, ok := ws.(remotessh.ChunkWriter)
		if !ok {
			return failAll(remotessh.ErrHelperOutdated.Error())
		}
		saver = &remoteAttachmentSaver{io: ws, writer: writer}
	} else {
		r, err := os.OpenRoot(root)
		if err != nil {
			return failAll("cannot open the project folder")
		}
		defer r.Close()
		saver = &localAttachmentSaver{root: r}
	}
	saver.exclude(ctx)
	for _, a := range pending {
		saved, err := e.saveAttachment(ctx, saver, t.ID, dir, a)
		if err == nil && persist {
			err = e.store.SetAttachmentWorkspacePath(ctx, t.ID, a.ID, saved)
		}
		if err != nil {
			if ctx.Err() != nil {
				return failed
			}
			failed[a.ID] = err.Error()
		}
	}
	return failed
}

// Project chats get one folder per conversation; direct chats one per Bot.
func attachmentChatFolder(t *core.Task) string {
	if t.Channel == core.ChannelDirect || t.ConversationID == "" {
		return "direct-" + t.AssignedEmployeeID
	}
	return t.ConversationID
}

type attachmentSaver interface {
	// taken lists existing names in dir (none when dir is missing).
	taken(ctx context.Context, dir string) (map[string]bool, error)
	// save publishes a new file at dir/name; errAttachmentExists if taken.
	save(ctx context.Context, dir, name string, size int64, open func() (io.ReadCloser, error)) error
	// exclude keeps uploads out of git status via .git/info/exclude (best effort).
	exclude(ctx context.Context)
}

var errAttachmentExists = errors.New("attachment destination exists")

const excludeLine = "/" + core.AttachmentUploadDir + "/"

func (e *Engine) saveAttachment(ctx context.Context, s attachmentSaver, taskID, dir string, a core.Attachment) (string, error) {
	open := func() (io.ReadCloser, error) { return e.store.AttachmentReader(ctx, taskID, a) }
	base := a.Name
	if _, local := s.(*localAttachmentSaver); local && runtime.GOOS == "windows" {
		base = windowsFileName(base)
	}
	for attempt := 0; attempt < 2; attempt++ {
		taken, err := s.taken(ctx, dir)
		if err != nil {
			return "", fmt.Errorf("cannot list %s: %w", dir, err)
		}
		name := freeAttachmentName(base, taken)
		if name == "" {
			return "", errors.New("too many files with this name in " + dir)
		}
		err = s.save(ctx, dir, name, a.Size, open)
		if errors.Is(err, errAttachmentExists) {
			continue // created concurrently; choose again
		}
		if err != nil {
			return "", err
		}
		return dir + "/" + name, nil
	}
	return "", errors.New("could not choose a free file name in " + dir)
}

// freeAttachmentName keeps the user's name, adding " (2)", " (3)"… before the
// extension when it is taken. Temporary upload names are never offered.
func freeAttachmentName(name string, taken map[string]bool) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" {
		stem, ext = name, ""
	}
	for i := 1; i <= 100; i++ {
		candidate := name
		if i > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if !taken[candidate] && !taken[foldedName(candidate)] && !strings.HasPrefix(candidate, ".botsteam-upload-") {
			return candidate
		}
	}
	return ""
}

func containsLine(content, line string) bool {
	for _, l := range strings.Split(content, "\n") {
		if strings.TrimSpace(l) == line {
			return true
		}
	}
	return false
}

func appendLine(content, line string) string {
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content + line + "\n"
}

// localAttachmentSaver writes through os.Root, so links cannot escape the
// project, and hard-links the finished file so an existing name is never replaced.
type localAttachmentSaver struct{ root *os.Root }

func (l *localAttachmentSaver) taken(_ context.Context, dir string) (map[string]bool, error) {
	out := map[string]bool{}
	entries, err := fs.ReadDir(l.root.FS(), dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	for _, entry := range entries {
		out[entry.Name()] = true
		if runtime.GOOS == "windows" { // NTFS names are case-insensitive.
			out[foldedName(entry.Name())] = true
		}
	}
	return out, err
}

func (l *localAttachmentSaver) save(ctx context.Context, dir, name string, _ int64, open func() (io.ReadCloser, error)) error {
	if err := l.root.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create %s", dir)
	}
	temp := dir + "/.botsteam-upload-" + randomHex(16)
	f, err := l.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("cannot write into %s", dir)
	}
	defer l.root.Remove(temp)
	src, err := open()
	if err == nil {
		_, err = io.Copy(f, &ctxReader{ctx: ctx, r: src}) // fails on a digest mismatch
		src.Close()
	}
	if err == nil {
		err = f.Chmod(0o644)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = l.root.Link(temp, dir+"/"+name); errors.Is(err, fs.ErrExist) {
		return errAttachmentExists
	}
	return err
}

// foldedName is a case-insensitive lookup key that cannot collide with a real
// file name; only Windows listings add it.
func foldedName(name string) string { return "\x00" + strings.ToLower(name) }

// windowsFileName makes an uploaded name creatable on Windows: characters
// Win32 rejects become "_", trailing dots/spaces are dropped and reserved
// device names (CON, NUL.txt, COM1.log…) get a "_" prefix.
func windowsFileName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"|?*\/`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(name, " .")
	stem, _, _ := strings.Cut(name, ".")
	switch strings.ToUpper(strings.TrimRight(stem, " ")) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
		name = "_" + name
	}
	if name == "" {
		return "_"
	}
	return name
}

func (l *localAttachmentSaver) exclude(context.Context) {
	if info, err := l.root.Lstat(".git"); err != nil || !info.IsDir() {
		return // not a repository, or a worktree/submodule .git file
	}
	content, err := l.root.ReadFile(".git/info/exclude")
	if err != nil && !errors.Is(err, fs.ErrNotExist) || containsLine(string(content), excludeLine) {
		return
	}
	if l.root.MkdirAll(".git/info", 0o755) == nil {
		_ = l.root.WriteFile(".git/info/exclude", []byte(appendLine(string(content), excludeLine)), 0o644)
	}
}

// remoteAttachmentSaver streams ordered chunks to the SSH helper, which
// verifies the SHA-256 and links the file into place without replacing.
type remoteAttachmentSaver struct {
	io     remotessh.WorkspaceIO
	writer remotessh.ChunkWriter
}

func (r *remoteAttachmentSaver) taken(ctx context.Context, dir string) (map[string]bool, error) {
	out := map[string]bool{}
	entries, err := r.io.List(ctx, dir)
	if errors.Is(err, remotessh.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	for _, entry := range entries {
		out[entry.Name] = true
	}
	return out, err
}

func (r *remoteAttachmentSaver) save(ctx context.Context, dir, name string, size int64, open func() (io.ReadCloser, error)) error {
	src, err := open()
	if err != nil {
		return err
	}
	defer src.Close()
	target, token := dir+"/"+name, randomHex(16)
	abort := func(err error) error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), remoteAbortTimeout)
		defer cancel()
		_ = r.writer.WriteChunk(cleanup, remotessh.UploadChunk{Path: target, Token: token, Abort: true})
		return err
	}
	hash := sha256.New()
	buffer := make([]byte, remotessh.MaxChunkBytes)
	for offset := int64(0); offset < size; {
		n := int64(len(buffer))
		if size-offset < n {
			n = size - offset
		}
		if _, err = io.ReadFull(src, buffer[:n]); err != nil {
			return abort(errors.New("attachment read failed"))
		}
		hash.Write(buffer[:n])
		chunk := remotessh.UploadChunk{Path: target, Token: token, Offset: offset, Data: buffer[:n], Total: size}
		if offset+n == size {
			// Reading past the end makes the store verify size and digest first.
			if extra, err := src.Read(make([]byte, 1)); extra != 0 || !errors.Is(err, io.EOF) {
				return abort(errors.New("attachment integrity check failed"))
			}
			chunk.SHA256 = hex.EncodeToString(hash.Sum(nil))
		}
		if err = r.writer.WriteChunk(ctx, chunk); err != nil {
			if errors.Is(err, remotessh.ErrExists) {
				return errAttachmentExists
			}
			return abort(err)
		}
		offset += n
	}
	return nil
}

func (r *remoteAttachmentSaver) exclude(ctx context.Context) {
	entries, err := r.io.List(ctx, "")
	if err != nil {
		return
	}
	repo := false
	for _, entry := range entries {
		repo = repo || entry.Name == ".git" && entry.Directory
	}
	if !repo {
		return
	}
	const name = ".git/info/exclude"
	current, err := r.io.Read(ctx, name)
	version := current.Version
	if errors.Is(err, remotessh.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		version, err = "missing", nil
	}
	if err != nil || containsLine(current.Content, excludeLine) {
		return
	}
	_, _ = r.io.Apply(ctx, name, version, appendLine(current.Content, excludeLine))
}

const remoteAbortTimeout = 10 * time.Second // best-effort temporary-file removal

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
