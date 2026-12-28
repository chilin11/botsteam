package acp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const vaultImageName = "home.sparseimage"
const hdiutil = "/usr/bin/hdiutil"

// Fixed per account; see openVaultWithKey for why it must not be random.
const vaultMountName = ".mounted"

// Each account is a direct child of the managed accounts directory. Only a
// lease returned by this process may be used to launch an isolated command.
var accountLeases sync.Map // absolute HOME -> *accountLease

type accountLease struct {
	dir, image, mount, home string
	imageID, homeID         os.FileInfo
	attachmentPID           int
	fsID                    unix.Fsid
}

type vaultDisk struct {
	Path      string `json:"image-path"`
	Encrypted bool   `json:"image-encrypted"`
	PID       int    `json:"hdid-pid"`
	Entities  []struct {
		Device string `json:"dev-entry"`
		Mount  string `json:"mount-point"`
	} `json:"system-entities"`
}

func vaultPlist(v any, args ...string) error {
	p, err := runVaultTool(nil, hdiutil, args...)
	if err == nil {
		var j []byte
		j, err = runVaultTool(p, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
		if err == nil {
			err = json.Unmarshal(j, v)
		}
	}
	if err != nil {
		return errors.New("could not verify disk image metadata")
	}
	return nil
}

// Require one unambiguous backing image -> mounted filesystem mapping from
// DiskImages and independently corroborate it with the kernel's statfs data.
func (l *accountLease) disk() (*vaultDisk, error) {
	var info struct {
		Images []vaultDisk `json:"images"`
	}
	if err := vaultPlist(&info, "info", "-plist"); err != nil || info.Images == nil {
		return nil, errors.New("could not verify attached disk images")
	}
	var found *vaultDisk
	for i := range info.Images {
		d := &info.Images[i]
		if d.Path == l.image {
			if found != nil {
				return nil, errors.New("multiple attachments for account vault")
			}
			found = d
		} else {
			for _, e := range d.Entities {
				if l.mount != "" && e.Mount == l.mount {
					return nil, errors.New("unexpected image at vault mountpoint")
				}
			}
		}
	}
	return found, nil
}

func (l *accountLease) verify() (unix.Fsid, error) {
	var st unix.Statfs_t
	d, err := l.disk()
	if err != nil {
		return st.Fsid, err
	}
	fi, err := os.Lstat(l.image)
	if err != nil || !os.SameFile(fi, l.imageID) || d == nil || !d.Encrypted || len(d.Entities) != 1 || d.Entities[0].Mount != l.mount || !strings.HasPrefix(d.Entities[0].Device, "/dev/disk") {
		return st.Fsid, errors.New("account vault attachment identity mismatch")
	}
	if d.PID <= 0 || l.attachmentPID != 0 && l.attachmentPID != d.PID {
		return st.Fsid, errors.New("account vault attachment was replaced")
	}
	if unix.Statfs(l.mount, &st) != nil || unix.ByteSliceToString(st.Mntonname[:]) != l.mount || unix.ByteSliceToString(st.Mntfromname[:]) != d.Entities[0].Device || unix.ByteSliceToString(st.Fstypename[:]) != "hfs" || st.Owner != uint32(os.Getuid()) {
		return st.Fsid, errors.New("account vault filesystem identity mismatch")
	}
	if l.attachmentPID == 0 {
		l.attachmentPID = d.PID
	} // initialized before publishing a lease
	return st.Fsid, nil
}

func (l *accountLease) verifyHome() error {
	if id, err := l.verify(); err != nil || id != l.fsID {
		return errors.New("isolated command account mount changed")
	}
	fi, err := privateVaultPath(l.home, true)
	var st unix.Statfs_t
	if err != nil || !os.SameFile(fi, l.homeID) || unix.Statfs(l.home, &st) != nil || st.Fsid != l.fsID || unix.ByteSliceToString(st.Mntonname[:]) != l.mount {
		return errors.New("isolated command home is not on the verified account volume")
	}
	return nil
}

// detach runs only without live leases, after every Run's process group is
// confirmed gone. What still holds the volume is a daemon that left its group
// (such as `adb start-server`, whose log is in the Run's TMPDIR). It is not ours
// to kill and may never exit, so a verified volume is finally ejected by force.
func (l *accountLease) detach() error {
	if d, err := l.disk(); err != nil {
		return err
	} else if d == nil {
		return l.confirmDetached() // already ejected
	}
	if err := l.eject(); err != nil {
		time.Sleep(500 * time.Millisecond) // a short-lived reader may let go
		if err = l.eject(); err != nil {
			if err = l.eject("-force"); err != nil {
				return err
			}
		}
	}
	return l.confirmDetached()
}

// unmountedDevice returns this vault's device if its volume was unmounted but
// the image is still attached (an interrupted eject, or `umount`).
func (l *accountLease) unmountedDevice() string {
	d, err := l.disk()
	if err != nil || d == nil || !d.Encrypted || d.PID <= 0 || l.attachmentPID != 0 && l.attachmentPID != d.PID || len(d.Entities) != 1 || d.Entities[0].Mount != "" || !strings.HasPrefix(d.Entities[0].Device, "/dev/disk") {
		return ""
	}
	if fi, err := os.Lstat(l.image); err != nil || !os.SameFile(fi, l.imageID) {
		return ""
	}
	return d.Entities[0].Device
}

func (l *accountLease) eject(flags ...string) error {
	if device := l.unmountedDevice(); device != "" { // nothing mounted, so never forced
		if _, err := runVaultTool(nil, hdiutil, "detach", device); err != nil {
			return errors.New("could not detach account vault")
		}
		return nil
	}
	if id, err := l.verify(); err != nil || id != l.fsID {
		return errors.New("refusing to detach an unverified account vault")
	}
	if _, err := runVaultTool(nil, hdiutil, append([]string{"detach", l.mount}, flags...)...); err != nil {
		return errors.New("could not detach account vault")
	}
	return nil
}

func (l *accountLease) confirmDetached() error {
	d, err := l.disk()
	if err != nil || d != nil {
		return errors.New("could not confirm account vault detach")
	}
	var st unix.Statfs_t
	if err := unix.Statfs(l.mount, &st); err == nil {
		if unix.ByteSliceToString(st.Mntonname[:]) == l.mount || st.Fsid == l.fsID {
			return errors.New("account vault mountpoint is still in use")
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

func privateVaultPath(path string, directory bool) (os.FileInfo, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	st := fi.Sys().(*syscall.Stat_t)
	if st.Uid != uint32(os.Getuid()) || fi.Mode().Perm()&0o077 != 0 || directory && !fi.IsDir() || !directory && (!fi.Mode().IsRegular() || st.Nlink != 1) {
		return nil, errors.New("unsafe ownership, permissions or type for account vault path")
	}
	return fi, nil
}

// prepareVaultMount creates (or, after a crash, re-validates) the fixed,
// empty, owner-only mountpoint. The caller holds the account directory flock.
func prepareVaultMount(path string) error {
	if err := os.Mkdir(path, 0o500); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || st.Uid != uint32(os.Getuid()) || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("unsafe ownership, permissions or type for account vault mountpoint")
	}
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil || unix.ByteSliceToString(fs.Mntonname[:]) == path {
		return errors.New("account vault mountpoint is still in use; eject it first")
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
		return errors.New("account vault mountpoint is not empty")
	}
	return os.Chmod(path, 0o500) // the underlying directory stays empty and read-only
}

// removeAccountVault deletes a detached account vault: Keychain disk key
// first (so a failure leaves a retryable, intact vault), then the directory.
func removeAccountVault(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	dirID, err := privateVaultPath(dir, true)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(real, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	if fi, e := lock.Stat(); e != nil || !os.SameFile(fi, dirID) || unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return errors.New("account vault is busy or unavailable")
	}
	l := &accountLease{dir: real, image: filepath.Join(real, vaultImageName)}
	if d, e := l.disk(); e != nil || d != nil {
		return errors.New("account vault is still attached; eject it before deleting")
	}
	if err := deleteVaultKey(real, runVaultTool); err != nil {
		return err
	}
	return os.RemoveAll(real)
}

func openAccountVault(dir string) (home string, release func() error, err error) {
	return openVaultWithKey(dir, func(dir string, fresh bool) ([]byte, error) { return vaultPassphrase(dir, fresh, runVaultTool) })
}

func openVaultWithKey(dir string, key func(string, bool) ([]byte, error)) (home string, release func() error, err error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return "", nil, errors.New("account vault requires a private absolute directory")
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", nil, err
	}
	mkErr := os.Mkdir(dir, 0o700)
	if mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
		return "", nil, mkErr
	}
	createdDir := mkErr == nil
	// Resolve system aliases such as /var, but never follow a symlink in the
	// account slot itself. flock the directory inode (no unlinkable lockfile).
	dirID, err := privateVaultPath(dir, true)
	if err != nil {
		return "", nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, err
	}
	lock, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			lock.Close()
		}
	}()
	if fi, e := lock.Stat(); e != nil || !os.SameFile(fi, dirID) || unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return "", nil, errors.New("account vault is busy or unavailable")
	}
	keyAcquired := false
	defer func() {
		// Remove an empty directory we just created if opening fails before a
		// Keychain key is acquired; runs while holding flock (before lock.Close).
		if err != nil && createdDir && !keyAcquired {
			_ = os.Remove(dir)
		}
	}()
	l := &accountLease{dir: dir, image: filepath.Join(dir, vaultImageName), mount: filepath.Join(dir, vaultMountName)}
	d, err := l.disk()
	if err != nil {
		return "", nil, err
	}
	if d != nil {
		// The directory lock excludes live leases. Never adopt a leftover mount:
		// verify and eject it, then authenticate again for a fresh lease.
		old := *l
		old.attachmentPID = d.PID
		old.imageID, err = privateVaultPath(old.image, false)
		if err != nil {
			return "", nil, err
		}
		if old.unmountedDevice() == "" {
			old.fsID, err = old.verify()
			if err != nil {
				return "", nil, err
			}
		}
		if err = old.detach(); err != nil {
			return "", nil, err
		}
	}
	_, err = privateVaultPath(l.image, false)
	fresh := errors.Is(err, os.ErrNotExist)
	if !fresh && err != nil {
		return "", nil, err
	}
	pass, err := key(dir, fresh)
	if err != nil {
		return "", nil, err
	}
	keyAcquired = true
	defer clear(pass)
	// hdiutil documents a NUL-terminated passphrase on non-tty stdin.
	input := append(pass, 0)
	defer clear(input)
	if fresh {
		stage, err := os.MkdirTemp(dir, ".creating-")
		if err != nil {
			return "", nil, err
		}
		defer os.Remove(stage)
		tmp := filepath.Join(stage, vaultImageName)
		defer os.Remove(tmp)
		if _, err := runVaultTool(input, hdiutil, "create", "-type", "SPARSE", "-fs", "Journaled HFS+", "-layout", "NONE", "-size", "4g", "-volname", "BotsTeam ACP", "-nospotlight", "-encryption", "AES-256", "-stdinpass", tmp); err != nil {
			return "", nil, errors.New("could not create encrypted account vault")
		}
		if err := os.Chmod(tmp, 0o600); err != nil {
			return "", nil, err
		}
		if err := unix.RenamexNp(tmp, l.image, unix.RENAME_EXCL); err != nil {
			return "", nil, err
		}
	}
	l.imageID, err = privateVaultPath(l.image, false)
	if err != nil {
		return "", nil, err
	}
	var meta struct {
		Encrypted bool `json:"encrypted"`
	}
	if vaultPlist(&meta, "isencrypted", "-plist", l.image) != nil || !meta.Encrypted {
		return "", nil, errors.New("account vault image is not verifiably encrypted")
	}
	// A stable mountpoint keeps HOME, and so agy's system prompt (which embeds
	// skill paths under HOME), byte-identical across Runs: a random one made the
	// first request of every resumed Run a full prompt-cache miss. It is inside
	// this account's own directory, so it can only ever hold this account's
	// image. Old leases still cannot act on a later mount: release removes the
	// lease before detaching, and verify() pins the attachment PID and fsid.
	if err := prepareVaultMount(l.mount); err != nil {
		return "", nil, err
	}
	if _, err := runVaultTool(input, hdiutil, "attach", "-stdinpass", "-nobrowse", "-noautoopen", "-owners", "on", "-mount", "required", "-mountpoint", l.mount, l.image); err != nil {
		os.Remove(l.mount)
		return "", nil, errors.New("could not attach encrypted account vault")
	}
	l.fsID, err = l.verify()
	if err != nil {
		return "", nil, err
	} // never detach an unidentified volume
	l.home = filepath.Join(l.mount, "home")
	if err = os.Mkdir(l.home, 0o700); err == nil || errors.Is(err, os.ErrExist) {
		l.homeID, err = privateVaultPath(l.home, true)
		if err == nil {
			err = l.verifyHome()
		}
	}
	if err != nil {
		return "", nil, errors.Join(err, l.detach())
	}
	accountLeases.Store(l.home, l)
	var mu sync.Mutex
	released := false
	// A failed release keeps the directory lock and may be called again.
	return l.home, func() error {
		mu.Lock()
		defer mu.Unlock()
		if released {
			return nil
		}
		accountLeases.CompareAndDelete(l.home, l)
		if err := l.detach(); err != nil {
			return err
		}
		if err := os.Remove(l.mount); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		released = true
		lock.Close()
		return nil
	}, nil
}
