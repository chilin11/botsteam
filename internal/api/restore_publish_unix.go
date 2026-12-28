//go:build darwin || linux

package api

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"botsteam/internal/store"
	"golang.org/x/sys/unix"
)

const restoreSupported = true

func restoreParent(root, path string) (*os.File, error) {
	fd, err := unix.Open(root, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		next, err := unix.Openat(fd, part, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), filepath.Join(root, filepath.Dir(path))), nil
}
func sampleRestoreAt(dir *os.File, name string) (string, bool, uint32, error) {
	var info unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &info, unix.AT_SYMLINK_NOFOLLOW); err == unix.ENOENT {
		return fileVersion(nil), false, 0, nil
	} else if err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
		return "", false, 0, os.ErrInvalid
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", false, 0, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Size() > maxFileBytes || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return "", false, 0, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil || !isText(data) || int64(len(data)) != st.Size() {
		return "", false, 0, os.ErrInvalid
	}
	after, err := f.Stat()
	var current unix.Stat_t
	if err != nil || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) || unix.Fstatat(int(dir.Fd()), name, &current, unix.AT_SYMLINK_NOFOLLOW) != nil || current.Ino != info.Ino || current.Dev != info.Dev || uint64(current.Ino) != uint64(st.Sys().(*syscall.Stat_t).Ino) || current.Nlink != 1 || current.Mode != info.Mode {
		return "", false, 0, os.ErrInvalid
	}
	return fileVersion(data), true, uint32(st.Mode().Perm()), nil
}
func matchRestoreAt(dir *os.File, name string, exists bool, hash string, mode uint32) string {
	got, present, perm, err := sampleRestoreAt(dir, name)
	if err != nil {
		return "unsupported_file_type"
	}
	if present != exists || present && (perm != mode || got != hash) {
		return "file_modified_after_turn"
	}
	return ""
}
func compareRestore(root string, vault *os.File, id string, f restoreFile) (store.RestoreComparison, error) {
	c := store.RestoreComparison{Path: f.Path, OriginalHash: f.CurrentHash, TargetHash: f.TargetHash, OriginalExists: f.CurrentExists, TargetExists: f.TargetExists, Status: "externally_modified"}
	dir, err := restoreParent(root, f.Path)
	if err != nil {
		return c, err
	}
	defer dir.Close()
	c.CurrentHash, c.CurrentExists, c.CurrentMode, err = sampleRestoreAt(dir, filepath.Base(f.Path))
	if err != nil {
		return c, err
	}
	if !c.CurrentExists || c.CurrentMode == f.Mode {
		switch {
		case c.CurrentExists == f.CurrentExists && c.CurrentHash == f.CurrentHash:
			c.Status = "not_applied"
		case c.CurrentExists == f.TargetExists && c.CurrentHash == f.TargetHash:
			c.Status = "applied"
		}
	}
	if f.CurrentExists {
		tmp := restoreTempName(id, f.Path)
		object := tmp
		if f.TargetExists {
			object += exchangedSuffix
		}
		hash, exists, _, err := sampleRestoreAt(vault, object)
		if err != nil {
			return c, err
		}
		if exists {
			c.Preservation = "confirmed"
			c.PreservedObject = object
			c.PreservedHash = hash
		} else if f.TargetExists {
			hash, exists, _, err := sampleRestoreAt(vault, tmp)
			if err != nil {
				return c, err
			}
			if exists {
				c.Preservation = "unknown"
				c.UnconfirmedHash = hash
			}
		}
	}
	return c, nil
}
func checkRestoreFile(root string, f restoreFile) string {
	dir, err := restoreParent(root, f.Path)
	if err != nil {
		return "unsupported_file_type"
	}
	defer dir.Close()
	return matchRestoreAt(dir, filepath.Base(f.Path), f.CurrentExists, f.CurrentHash, f.Mode)
}

// Exchange retains the displaced object. If another process won the last
// race, never unlink its version or silently replace yet another live edit.
func publishRestore(root string, f restoreFile, vault *os.File, tmp string) string {
	dir, err := restoreParent(root, f.Path)
	if err != nil {
		return "unsupported_file_type"
	}
	defer dir.Close()
	fd := int(dir.Fd())
	name := filepath.Base(f.Path)
	vaultFD := int(vault.Fd())
	if f.TargetExists {
		n, err := unix.Openat(vaultFD, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if err != nil {
			return "publication_failed"
		}
		file := os.NewFile(uintptr(n), tmp)
		_, err = file.Write(f.target)
		if err == nil {
			err = file.Chmod(os.FileMode(f.Mode))
		}
		if err == nil {
			err = file.Sync()
		}
		if closeErr := file.Close(); err != nil || closeErr != nil {
			unix.Unlinkat(vaultFD, tmp, 0)
			return "publication_failed"
		}
	}
	if reason := matchRestoreAt(dir, name, f.CurrentExists, f.CurrentHash, f.Mode); reason != "" {
		if f.TargetExists {
			unix.Unlinkat(vaultFD, tmp, 0)
		}
		return reason
	}
	if f.TargetExists {
		err = restoreRename(vaultFD, tmp, fd, name, f.CurrentExists)
	} else {
		err = restoreRename(fd, name, vaultFD, tmp, false)
	}
	if err != nil {
		if f.TargetExists {
			unix.Unlinkat(vaultFD, tmp, 0)
		}
		return "publication_failed"
	}
	// Only promote a displaced inode. Until promotion the private name
	// could refer to either side of the exchange, including on older builds.
	if f.CurrentExists && f.TargetExists {
		if restoreRename(vaultFD, tmp, vaultFD, tmp+exchangedSuffix, false) != nil {
			return "cleanup_unconfirmed"
		}
		tmp += exchangedSuffix
	}
	if f.CurrentExists && matchRestoreAt(vault, tmp, true, f.CurrentHash, f.Mode) != "" {
		return "concurrent_edit_preserved"
	}
	if reason := matchRestoreAt(dir, name, f.TargetExists, f.TargetHash, f.Mode); reason != "" {
		return "concurrent_edit_preserved"
	}
	// The displaced inode remains reachable even when a pre-existing writer
	// flushes its file descriptor long after the transaction commits.
	if dir.Sync() != nil || vault.Sync() != nil {
		return "cleanup_unconfirmed"
	}
	return ""
}

func nativeRenameUnsupported(err error) bool {
	return err == unix.ENOSYS || err == unix.EINVAL || err == unix.ENOTSUP || err == unix.EOPNOTSUPP || err == unix.EXDEV
}

// Only (false, false, nil) permits a revalidated checkpoint publication.
func (s *Server) publishNativeTracked(dir, tmp, name string, mode os.FileMode, before, after string, exists bool, vault *os.File, object string) (bool, bool, error) {
	parent, err := restoreParent(dir, filepath.ToSlash(name))
	if err != nil {
		return false, false, err
	}
	defer parent.Close()
	old, next := filepath.Base(name), filepath.Base(tmp)
	fd := int(parent.Fd())
	if reason := matchRestoreAt(parent, old, exists, before, uint32(mode)); reason != "" {
		var st unix.Stat_t
		if reason == "unsupported_file_type" && exists && unix.Fstatat(fd, old, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG && (st.Nlink != 1 || st.Mode&(unix.S_ISUID|unix.S_ISGID|unix.S_ISVTX) != 0) {
			return false, false, nil
		}
		return false, false, os.ErrExist
	}
	rename := s.nativeRename
	if rename == nil {
		rename = restoreRename
	}
	if !exists {
		err = rename(fd, next, fd, old, false)
		if nativeRenameUnsupported(err) {
			return false, false, nil
		}
		return err == nil, false, err
	}
	dest := int(vault.Fd())
	if err = rename(fd, next, dest, object, false); err != nil {
		if nativeRenameUnsupported(err) {
			return false, false, nil
		}
		return false, false, err
	}
	if err = rename(dest, object, fd, old, true); err != nil {
		// The checkpoint is already in the vault. Never overwrite a reused temp name.
		if moveErr := restoreRename(dest, object, fd, next, false); moveErr != nil {
			return false, true, moveErr
		}
		if nativeRenameUnsupported(err) {
			return false, false, nil
		}
		return false, false, err
	}
	if parent.Sync() != nil || vault.Sync() != nil || matchRestoreAt(vault, object, true, before, uint32(mode)) != "" || matchRestoreAt(parent, old, true, after, uint32(mode)) != "" {
		return false, true, os.ErrExist
	}
	return true, false, nil
}

// publishNativeDeleteTracked atomically moves a deleted file into the recovery
// vault while confirming its exact pre-image and removal.
func (s *Server) publishNativeDeleteTracked(dir, name string, mode os.FileMode, before string, vault *os.File, object string) (bool, bool, error) {
	if vault == nil {
		return false, false, nil
	}
	parent, err := restoreParent(dir, filepath.ToSlash(name))
	if err != nil {
		return false, false, err
	}
	defer parent.Close()
	old := filepath.Base(name)
	fd := int(parent.Fd())
	if reason := matchRestoreAt(parent, old, true, before, uint32(mode)); reason != "" {
		return false, false, os.ErrExist
	}
	rename := s.nativeRename
	if rename == nil {
		rename = restoreRename
	}
	dest := int(vault.Fd())
	if err = rename(fd, old, dest, object, false); err != nil {
		if nativeRenameUnsupported(err) {
			return false, false, nil
		}
		return false, false, err
	}
	if parent.Sync() != nil || vault.Sync() != nil || matchRestoreAt(vault, object, true, before, uint32(mode)) != "" || matchRestoreAt(parent, old, false, fileVersion(nil), uint32(mode)) != "" {
		return false, true, os.ErrExist
	}
	return true, false, nil
}

func openRecoveryVault(dir string) (*os.File, error) {
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), dir)
	info, err := f.Stat()
	if err != nil || info.Mode().Perm() != 0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		f.Close()
		return nil, os.ErrPermission
	}
	return f, nil
}
func sameRestoreVolume(vault *os.File, dir string) bool {
	a, err := vault.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(dir)
	return err == nil && a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev
}
