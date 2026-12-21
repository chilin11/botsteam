//go:build linux || darwin

package remotessh

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path"

	"botsteam/internal/permissions"
	"strconv"
	"strings"
)

type nativeRoot struct{ fd int }

// denied reports an OS permission refusal for the SSH user (not an escape).
func denied(e error) bool {
	return errors.Is(e, unix.EACCES) || errors.Is(e, unix.EPERM) || errors.Is(e, unix.EROFS)
}

// currentUID is replaceable in tests; production compares file owners to it.
var currentUID = os.Geteuid

// newFileMode matches ordinary tools (and the local app's 0644 default): new
// text files get 0666 minus the helper's umask, never fewer owner bits.
func newFileMode() uint32 {
	if raw, e := os.ReadFile("/proc/self/status"); e == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if value, ok := strings.CutPrefix(line, "Umask:"); ok {
				if mask, e := strconv.ParseUint(strings.TrimSpace(value), 8, 32); e == nil {
					return (0o666 &^ uint32(mask)) | 0o600
				}
			}
		}
	}
	return 0o644
}

// fileIdentity names one inode version; a change means the file was replaced
// or rewritten while it was being downloaded.
func fileIdentity(st os.FileInfo) string {
	if s, ok := st.Sys().(*unix.Stat_t); ok {
		return fmt.Sprintf("%d:%d:%d:%d", s.Dev, s.Ino, st.Size(), st.ModTime().UnixNano())
	}
	return fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
}

func openNativeRoot(path string) (nativeRoot, string, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		return nativeRoot{}, "", e
	}
	var st unix.Stat_t
	if e = unix.Fstat(fd, &st); e != nil {
		unix.Close(fd)
		return nativeRoot{}, "", e
	}
	return nativeRoot{fd: fd}, fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}
func (n *nativeRoot) close() error {
	if n.fd < 0 {
		return nil
	}
	e := unix.Close(n.fd)
	n.fd = -1
	return e
}

// parent returns an independently pinned directory; every component is opened
// O_NOFOLLOW. Intermediate rename/symlink replacement cannot redirect an fd.
// A plainly missing component is reported as not-exist (so a new file's
// version is "missing"); links and non-directories remain ErrEscape.
func (n *nativeRoot) parent(p string) (int, string, error) {
	return n.walk(p, false)
}

// parentCreate is parent with mkdir -p semantics for a NEW file, matching the
// local write tool: each missing component is created with mkdirat in the
// pinned parent and reopened O_NOFOLLOW, so a racing symlink still fails.
func (n *nativeRoot) parentCreate(p string) (int, string, error) {
	return n.walk(p, true)
}

func (n *nativeRoot) walk(p string, create bool) (int, string, error) {
	if n.fd < 0 {
		return -1, "", os.ErrClosed
	}
	parts := strings.Split(p, "/")
	if len(parts) > 64 {
		return -1, "", ErrEscape
	}
	fd, e := unix.Dup(n.fd)
	if e != nil {
		return -1, "", e
	}
	unix.CloseOnExec(fd)
	for _, c := range parts[:len(parts)-1] {
		const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		next, e := unix.Openat(fd, c, flags, 0)
		if errors.Is(e, unix.ENOENT) && create {
			if e = unix.Mkdirat(fd, c, 0o755); e == nil || errors.Is(e, unix.EEXIST) {
				next, e = unix.Openat(fd, c, flags, 0)
			}
		}
		unix.Close(fd)
		if errors.Is(e, unix.ENOENT) {
			return -1, "", os.ErrNotExist
		}
		if denied(e) {
			return -1, "", fmt.Errorf("%w: cannot open or create folder %q", ErrPermission, c)
		}
		if e != nil {
			return -1, "", ErrEscape
		}
		fd = next
	}
	return fd, parts[len(parts)-1], nil
}
func (n *nativeRoot) read(p string) (*os.File, error) {
	return n.openRead(p, false)
}

// openRead pins each ancestor with parent and refuses links on the final open
// too. Search accepts directories for WalkDir, never special files.
func (n *nativeRoot) openRead(p string, allowDir bool) (*os.File, error) {
	fd, name, e := n.parent(p)
	if e != nil {
		return nil, e
	}
	defer unix.Close(fd)
	child, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if errors.Is(e, unix.ELOOP) {
		return nil, ErrEscape
	}
	if denied(e) {
		return nil, fmt.Errorf("%w: cannot read %q", ErrPermission, name)
	}
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(child), name)
	st, e := f.Stat()
	if e != nil || !(st.Mode().IsRegular() || allowDir && st.IsDir()) {
		f.Close()
		return nil, ErrEscape
	}
	return f, nil
}

// Check the final component without opening content, as well as all pinned
// no-follow parents. Only a genuine missing path is a valid creation target.
func (n *nativeRoot) checkCredentialPath(p string, mayCreate bool) error {
	_, err := n.stamp(p, mayCreate)
	return err
}

func (n *nativeRoot) list(p string, credentialSafe bool) ([]FileEntry, error) {
	if p == "" {
		p = "."
	}
	fd, name, e := n.parent(p)
	if e != nil {
		return nil, e
	}
	defer unix.Close(fd)
	child, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if denied(e) {
		return nil, fmt.Errorf("%w: cannot list folder %q", ErrPermission, name)
	}
	if errors.Is(e, unix.ENOENT) {
		return nil, os.ErrNotExist
	}
	if e != nil {
		return nil, ErrEscape
	}
	f := os.NewFile(uintptr(child), name)
	defer f.Close()
	entries, e := f.ReadDir(10001)
	if e != nil && e != io.EOF {
		return nil, e
	}
	if len(entries) > 10000 {
		return nil, errors.New("directory entry limit exceeded")
	}
	out := []FileEntry{}
	for _, entry := range entries {
		if credentialSafe && permissions.ClassifyPath(path.Join(p, entry.Name())) != permissions.PathNormal {
			continue
		}
		// Stat relative to the pinned directory handle, never by a path string.
		var st unix.Stat_t
		if e := unix.Fstatat(int(f.Fd()), entry.Name(), &st, unix.AT_SYMLINK_NOFOLLOW); e != nil {
			if errors.Is(e, unix.ENOENT) {
				continue // removed concurrently
			}
			return nil, e
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFREG:
			out = append(out, FileEntry{Name: entry.Name(), Size: st.Size})
		case unix.S_IFDIR:
			out = append(out, FileEntry{Name: entry.Name(), Directory: true})
		}
	}
	return out, nil
}
func (n *nativeRoot) replace(p string, data []byte, expected string) error {
	walk := n.parent
	if expected == "missing" {
		walk = n.parentCreate
	}
	fd, name, e := walk(p)
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	// Verify AGAIN using the same pinned parent used for the atomic replacement.
	mode, gid := newFileMode(), -1
	current, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e == nil {
		f := os.NewFile(uintptr(current), name)
		var st unix.Stat_t
		if err := unix.Fstat(current, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			f.Close()
			return ErrEscape
		}
		b, err := io.ReadAll(io.LimitReader(f, MaxTextBytes+1))
		f.Close()
		if err != nil {
			return err
		}
		if len(b) > MaxTextBytes || digest(b) != expected {
			return ErrConflict
		}
		if int(st.Uid) != currentUID() {
			// A shared file owned by someone else: renaming a new file over it
			// would silently make the SSH user its owner. Edit in place instead.
			return writeInPlace(fd, name, &st, data)
		}
		mode, gid = uint32(st.Mode&0o777), int(st.Gid)
	} else if errors.Is(e, unix.ENOENT) {
		if expected != "missing" {
			return ErrConflict
		}
	} else if denied(e) {
		return fmt.Errorf("%w: cannot read %q", ErrPermission, name)
	} else {
		return ErrEscape
	}
	temp := ".botsteam-cas-" + randomID()
	tmp, e := unix.Openat(fd, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if denied(e) {
		return fmt.Errorf("%w: folder for %q is not writable", ErrPermission, name)
	}
	if e != nil {
		return e
	}
	defer unix.Unlinkat(fd, temp, 0)
	f := os.NewFile(uintptr(tmp), temp)
	_, e = f.Write(data)
	if e == nil && gid >= 0 {
		_ = unix.Fchown(tmp, -1, gid) // keep the file's group when allowed; before chmod (chown can clear setgid)
	}
	if e == nil {
		e = f.Chmod(os.FileMode(mode))
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	if e = unix.Renameat(fd, temp, fd, name); e != nil {
		if denied(e) {
			return fmt.Errorf("%w: cannot replace %q", ErrPermission, name)
		}
		return e
	}
	return unix.Fsync(fd)
}

// upload writes one piece of a new file into a private temporary file in the
// pinned parent; the last piece verifies the digest and hard-links the result
// to its name, which fails (ErrExists) instead of replacing an existing file.
func (n *nativeRoot) upload(c UploadChunk) error {
	walk := n.parent
	if c.Offset == 0 && !c.Abort {
		walk = n.parentCreate
	}
	fd, name, e := walk(c.Path)
	if e != nil {
		if c.Abort && errors.Is(e, os.ErrNotExist) {
			return nil
		}
		return e
	}
	defer unix.Close(fd)
	temp := ".botsteam-upload-" + c.Token
	if c.Abort {
		if e = unix.Unlinkat(fd, temp, 0); e != nil && !errors.Is(e, unix.ENOENT) {
			return e
		}
		return nil
	}
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if c.Offset == 0 {
		flags |= unix.O_CREAT | unix.O_EXCL
	}
	tmp, e := unix.Openat(fd, temp, flags, 0600)
	if denied(e) {
		return fmt.Errorf("%w: folder for %q is not writable", ErrPermission, name)
	}
	if errors.Is(e, unix.EEXIST) || errors.Is(e, unix.ENOENT) {
		return ErrConflict // a restarted or foreign upload; the client aborts and retries
	}
	if e != nil {
		return ErrEscape
	}
	f := os.NewFile(uintptr(tmp), temp)
	defer f.Close()
	fail := func(err error) error { _ = unix.Unlinkat(fd, temp, 0); return err }
	var st unix.Stat_t
	if e = unix.Fstat(tmp, &st); e != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size != c.Offset {
		return fail(ErrConflict) // pieces must arrive in order, exactly once
	}
	if _, e = f.WriteAt(c.Data, c.Offset); e != nil {
		return fail(e)
	}
	if c.Offset+int64(len(c.Data)) < c.Total {
		return nil
	}
	if e = f.Sync(); e != nil {
		return fail(e)
	}
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return fail(e)
	}
	hash := sha256.New()
	if read, err := io.Copy(hash, io.LimitReader(f, c.Total+1)); err != nil || read != c.Total || hex.EncodeToString(hash.Sum(nil)) != c.SHA256 {
		return fail(errors.New("uploaded file checksum mismatch"))
	}
	if e = f.Chmod(os.FileMode(newFileMode())); e != nil {
		return fail(e)
	}
	if e = unix.Linkat(fd, temp, fd, name, 0); e != nil {
		if errors.Is(e, unix.EEXIST) {
			return fail(ErrExists)
		}
		if denied(e) {
			return fail(fmt.Errorf("%w: cannot create %q", ErrPermission, name))
		}
		return fail(e)
	}
	_ = unix.Unlinkat(fd, temp, 0)
	return unix.Fsync(fd)
}

// writeInPlace keeps owner, group, mode and hard links of a file the SSH user
// may write but does not own. It must still be the same inode that was checked.
func writeInPlace(fd int, name string, checked *unix.Stat_t, data []byte) error {
	w, e := unix.Openat(fd, name, unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if denied(e) {
		return fmt.Errorf("%w: %q belongs to another user and is not writable", ErrPermission, name)
	}
	if e != nil {
		return ErrEscape
	}
	f := os.NewFile(uintptr(w), name)
	defer f.Close()
	var now unix.Stat_t
	if unix.Fstat(w, &now) != nil || now.Dev != checked.Dev || now.Ino != checked.Ino || now.Mode&unix.S_IFMT != unix.S_IFREG {
		return ErrConflict
	}
	if e = f.Truncate(0); e == nil {
		_, e = f.WriteAt(data, 0)
	}
	if e == nil {
		e = f.Sync()
	}
	return e
}

func (n *nativeRoot) stamp(p string, create bool) (string, error) {
	fd, name, err := n.parent(p)
	if err == nil {
		defer unix.Close(fd)
		var st unix.Stat_t
		err = unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			if st.Mode&unix.S_IFMT != unix.S_IFREG {
				return "", ErrEscape
			}
			return digest([]byte(fmt.Sprintf("%d:%d:%d:%v:%v", st.Dev, st.Ino, st.Size, st.Mtim, st.Ctim))), nil
		}
	}
	if create && errors.Is(err, os.ErrNotExist) {
		return "missing", nil
	}
	return "", err
}
