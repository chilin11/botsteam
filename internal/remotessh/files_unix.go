//go:build linux || darwin

package remotessh

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"strings"
)

type nativeRoot struct{ fd int }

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
func (n *nativeRoot) parent(p string) (int, string, error) {
	if n.fd < 0 {
		return -1, "", os.ErrClosed
	}
	parts := strings.Split(p, "/")
	fd, e := unix.Dup(n.fd)
	if e != nil {
		return -1, "", e
	}
	unix.CloseOnExec(fd)
	for _, c := range parts[:len(parts)-1] {
		next, e := unix.Openat(fd, c, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if e != nil {
			return -1, "", ErrEscape
		}
		fd = next
	}
	return fd, parts[len(parts)-1], nil
}
func (n *nativeRoot) read(p string) (*os.File, error) {
	fd, name, e := n.parent(p)
	if e != nil {
		return nil, e
	}
	defer unix.Close(fd)
	child, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(e, unix.ELOOP) {
		return nil, ErrEscape
	}
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(child), name)
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, ErrEscape
	}
	return f, nil
}
func (n *nativeRoot) list(p string) ([]FileEntry, error) {
	if p == "" {
		p = "."
	}
	fd, name, e := n.parent(p)
	if e != nil {
		return nil, e
	}
	defer unix.Close(fd)
	child, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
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
	fd, name, e := n.parent(p)
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	// Verify AGAIN using the same pinned parent used for the atomic replacement.
	mode := uint32(0600)
	current, e := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e == nil {
		f := os.NewFile(uintptr(current), name)
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			f.Close()
			return ErrEscape
		}
		mode = uint32(st.Mode().Perm())
		b, err := io.ReadAll(io.LimitReader(f, MaxTextBytes+1))
		f.Close()
		if err != nil {
			return err
		}
		if len(b) > MaxTextBytes || digest(b) != expected {
			return ErrConflict
		}
	} else if errors.Is(e, unix.ENOENT) {
		if expected != "missing" {
			return ErrConflict
		}
	} else {
		return ErrEscape
	}
	temp := ".botsteam-cas-" + randomID()
	tmp, e := unix.Openat(fd, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return e
	}
	defer unix.Unlinkat(fd, temp, 0)
	f := os.NewFile(uintptr(tmp), temp)
	_, e = f.Write(data)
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
		return e
	}
	return unix.Fsync(fd)
}
