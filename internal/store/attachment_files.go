package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
)

func validAttachmentID(id string) bool {
	if len(id) != 52 || !strings.HasPrefix(id, "att_") {
		return false
	}
	for _, c := range id[4:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Attachment storage belongs to the local application's database, NOT a project
// workspace (including SSH projects). os.Root anchors operations against escape.
func (s *Store) attachmentRoot(ctx context.Context) (*os.Root, error) {
	var seq int
	var name, dbPath string
	if err := s.db.QueryRowContext(ctx, `SELECT seq,name,file FROM pragma_database_list WHERE name='main'`).Scan(&seq, &name, &dbPath); err != nil {
		return nil, err
	}
	if dbPath == "" {
		return nil, errors.New("attachments require a persistent private database")
	}
	parent, err := os.OpenRoot(filepath.Dir(dbPath))
	if err != nil {
		return nil, errors.New("private attachment storage unavailable")
	}
	defer parent.Close()
	dir := filepath.Base(dbPath) + ".attachments"
	if err = parent.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errors.New("cannot create private attachment storage")
	}
	info, err := parent.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !privateAttachmentMode(info.Mode()) {
		return nil, errors.New("attachment directory must be private (0700) and not a symlink")
	}
	root, err := parent.OpenRoot(dir)
	if err != nil {
		return nil, errors.New("cannot open private attachment storage")
	}
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		root.Close()
		return nil, errors.New("attachment directory changed")
	}
	return root, nil
}

// writeAttachmentStream copies at most MaxAttachmentBytes from r into a new
// private file, returning its size and SHA-256. A larger body is rejected and
// nothing is left behind.
func writeAttachmentStream(root *os.Root, id string, r io.Reader) (int64, string, error) {
	f, err := root.OpenFile(id, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, "", errors.New("cannot create private attachment")
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(r, core.MaxAttachmentBytes+1))
	if err == nil && (n < 1 || n > core.MaxAttachmentBytes) {
		err = errAttachmentSize
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(id)
		if errors.Is(err, errAttachmentSize) {
			return 0, "", err
		}
		return 0, "", errors.New("cannot save private attachment")
	}
	return n, hex.EncodeToString(hash.Sum(nil)), nil
}

var errAttachmentSize = errors.New("attachment must be 1 byte to 100 MiB")

// openAttachmentFile opens a stored attachment without following links and
// checks it is still the private regular file of the recorded size. Callers
// verify the returned digest while streaming when integrity matters.
func (s *Store) openAttachmentFile(ctx context.Context, a core.Attachment) (*os.File, string, error) {
	if !validAttachmentID(a.ID) || a.Size < 1 || a.Size > core.MaxAttachmentBytes {
		return nil, "", errors.New("invalid attachment metadata")
	}
	var digest string
	if err := s.db.QueryRowContext(ctx, `SELECT digest FROM attachments WHERE id=?`, a.ID).Scan(&digest); err != nil {
		return nil, "", err
	}
	root, err := s.attachmentRoot(ctx)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	before, err := root.Lstat(a.ID)
	if err != nil || !before.Mode().IsRegular() || !privateAttachmentMode(before.Mode()) || before.Size() != a.Size {
		return nil, "", errors.New("private attachment missing or unsafe")
	}
	f, err := root.Open(a.ID)
	if err != nil {
		return nil, "", errors.New("private attachment unavailable")
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() {
		f.Close()
		return nil, "", errors.New("private attachment changed")
	}
	return f, digest, nil
}

// readAttachmentBytes loads a small (inline) attachment and verifies its digest.
func (s *Store) readAttachmentBytes(ctx context.Context, a core.Attachment) ([]byte, error) {
	if a.Size > core.MaxAttachmentInlineBytes {
		return nil, errors.New("attachment too large to load into memory")
	}
	f, digest, err := s.openAttachmentFile(ctx, a)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, core.MaxAttachmentInlineBytes+1))
	if err != nil || int64(len(data)) != a.Size {
		return nil, errors.New("private attachment read failed")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, errors.New("private attachment integrity check failed")
	}
	return data, nil
}
