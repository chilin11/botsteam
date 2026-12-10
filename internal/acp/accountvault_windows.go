package acp

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"botsteam/internal/safefile"
	"golang.org/x/sys/windows"
)

const windowsVaultShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE

type windowsLeaseHome struct {
	id     windowsFileID
	native bool
}

var windowsVaultHomes sync.Map // lowercase fixed home -> windowsLeaseHome protected by the live lease
var deletingWindowsAccount = regexp.MustCompile(`^\.deleting-(a-[a-f0-9]{32})-[a-f0-9]{24}$`)
var errWindowsVaultInUse = errors.New("Antigravity account storage is in use by another BotsTeam process")
var errWindowsVaultOccupied = errors.New("Antigravity account files are in use; the account was not deleted. Close remaining Antigravity processes and try again")

func windowsVaultParent(dir string) ([]*os.File, error) {
	parent := filepath.Dir(dir)
	if !strings.EqualFold(filepath.Base(parent), "accounts") {
		return nil, errors.New("invalid Antigravity accounts directory")
	}
	pins, err := windowsPinDirs(filepath.Dir(parent), windowsVaultShare)
	if err != nil {
		return nil, err
	}
	if err = safefile.EnsurePrivateDir(parent); err == nil {
		var f *os.File
		f, _, err = windowsOpenPath(parent, true, windows.FILE_READ_ATTRIBUTES, windowsVaultShare)
		if err == nil {
			if err = safefile.CheckPrivateDir(parent); err == nil {
				return append(pins, f), nil
			}
			_ = f.Close()
		}
	}
	windowsCloseFiles(pins)
	return nil, err
}

func windowsVaultLock(path string) (*os.File, error) { return windowsPrivateLock(path, true) }

func windowsPrivateLock(path string, exclusive bool) (*os.File, error) {
	if f, err := safefile.CreatePrivateWindowsFile(path); err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, errWindowsVaultInUse
		}
		return nil, err
	}
	f, _, err := windowsOpenPath(path, false, windows.GENERIC_READ|windows.GENERIC_WRITE, windowsVaultShare)
	if err != nil {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, errWindowsVaultInUse
		}
		return nil, err
	}
	if st, e := f.Stat(); e != nil || !safefile.PrivateRegular(path, st) {
		_ = f.Close()
		return nil, errors.New("Antigravity requires a private account lease file")
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if err = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, errWindowsVaultInUse
		}
		return nil, err
	}
	return f, nil // closing the handle releases the byte-range lock
}

// Windows will not rename a directory containing an open lease handle, even
// when that handle shares deletion. This short accounts-level lock bridges the
// interval between verifying/closing the account lease and committing the
// directory rename. Runs hold only the per-account lease, not this guard.
func windowsVaultGuard(parent string) (*os.File, error) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, err := windowsVaultLock(filepath.Join(parent, ".vault.lock"))
		if !errors.Is(err, errWindowsVaultInUse) || time.Now().After(deadline) {
			return f, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (m *Manager) lockAccountRegistry() (func(), error) {
	pins, err := windowsPinDirChain(m.dir, windowsVaultShare, true)
	if err != nil {
		return nil, err
	}
	guard, err := windowsVaultGuard(m.dir)
	if err != nil {
		windowsCloseFiles(pins)
		return nil, err
	}
	return func() { _ = guard.Close(); windowsCloseFiles(pins) }, nil
}

func openAccountVault(dir string) (string, func() error, error) {
	registry := &Manager{dir: filepath.Dir(filepath.Dir(dir))}
	unlock, err := registry.lockAccountRegistry()
	if err != nil {
		return "", nil, err
	}
	defer unlock()
	list, err := registry.listLocked()
	if err != nil {
		return "", nil, err
	}
	id := filepath.Base(dir)
	if !list.contains(id) {
		return "", nil, errAccountChanged
	}
	pins, err := windowsVaultParent(dir)
	if err != nil {
		return "", nil, err
	}
	defer windowsCloseFiles(pins)
	if err := recoverWindowsAccountLocked(filepath.Dir(dir), id); err != nil {
		return "", nil, err
	}
	return openWindowsVaultLocked(dir, false, list.account(id).ProfileLayout == windowsNativeProfileLayout)
}

// Caller holds the registry guard. For a new, unpublished ID never accept a
// preexisting directory. Prepare and lease the vault before publishing it.
func openWindowsVaultLocked(dir string, fresh, native bool) (string, func() error, error) {
	if !accountIDPattern.MatchString(filepath.Base(dir)) {
		return "", nil, errors.New("invalid Antigravity account ID")
	}
	pins, err := windowsVaultParent(dir)
	if err != nil {
		return "", nil, err
	}
	success := false
	defer func() {
		if !success {
			windowsCloseFiles(pins)
		}
	}()
	if fresh {
		err = safefile.CreatePrivateNamedDir(dir)
	} else {
		err = safefile.EnsurePrivateDir(dir)
	}
	if err != nil {
		return "", nil, err
	}
	if fresh {
		parentCount := len(pins)
		defer func() {
			if !success {
				// Close only descendants so the failed vault can be removed.
				// Keep the validated parent chain pinned throughout cleanup.
				windowsCloseFiles(pins[parentCount:])
				pins = pins[:parentCount]
				_ = windowsRemoveAccountTree(dir)
			}
		}()
	}
	account, _, err := windowsOpenPath(dir, true, windows.FILE_READ_ATTRIBUTES, windowsVaultShare)
	if err != nil {
		return "", nil, err
	}
	pins = append(pins, account)
	if err := safefile.CheckPrivateDir(dir); err != nil {
		return "", nil, err
	}
	lease, err := windowsVaultLock(filepath.Join(dir, ".lease.lock"))
	if err != nil {
		return "", nil, err
	}
	pins = append(pins, lease)
	home := filepath.Join(dir, "home")
	if err = safefile.EnsurePrivateDir(home); err != nil {
		return "", nil, err
	}
	f, id, err := windowsOpenPath(home, true, windows.FILE_READ_ATTRIBUTES, windowsVaultShare)
	if err != nil {
		return "", nil, err
	}
	pins = append(pins, f)
	if err = safefile.CheckPrivateDir(home); err != nil {
		return "", nil, err
	}
	tmp := filepath.Join(home, "tmp")
	profile, appDir := accountProfilePaths(home, native)
	paths := []string{profile, filepath.Join(profile, appDir), tmp}
	if native {
		paths = append(paths, filepath.Join(home, "AppData"), filepath.Join(home, "AppData", "Roaming"), filepath.Join(home, "AppData", "Local"))
	}
	for _, path := range paths {
		if err = safefile.EnsurePrivateDir(path); err != nil {
			return "", nil, err
		}
		f, _, err := windowsOpenPath(path, true, windows.FILE_READ_ATTRIBUTES, windowsVaultShare)
		if err != nil {
			return "", nil, err
		}
		pins = append(pins, f)
		if err = safefile.CheckPrivateDir(path); err != nil {
			return "", nil, err
		}
	}
	if entries, e := os.ReadDir(tmp); e == nil {
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, "run-") || strings.HasPrefix(name, "login-") || strings.HasPrefix(name, "usage-") || strings.HasPrefix(name, ".retired-") {
				_ = windowsRemoveAccountTree(filepath.Join(tmp, name))
			}
		}
	}
	key := strings.ToLower(home)
	windowsVaultHomes.Store(key, windowsLeaseHome{id: id, native: native})
	success = true
	close := sync.OnceFunc(func() {
		windowsVaultHomes.Delete(key)
		windowsCloseFiles(pins)
	})
	return home, func() error { close(); return nil }, nil
}

// Do not traverse any kind of reparse point (not just Go's symlink types).
func windowsRemoveAccountTree(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0 && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		f, _, err := windowsOpenPath(path, true, windows.FILE_READ_ATTRIBUTES, windowsVaultShare)
		if err != nil {
			return err
		}
		entries, err := os.ReadDir(path)
		if err == nil {
			for _, entry := range entries {
				err = errors.Join(err, windowsRemoveAccountTree(filepath.Join(path, entry.Name())))
			}
		}
		_ = f.Close()
		if err != nil {
			return err
		}
	}
	return os.Remove(path)
}

func (m *Manager) prepareNewAccountVault() (func(), error) {
	if m.root().pool.openVault != nil {
		return nil, nil // test or externally supplied vault boundary
	}
	home, detach, err := openWindowsVaultLocked(m.dir, true, m.windowsNativeProfile())
	if err != nil {
		return nil, err
	}
	return m.adoptNewVault(home, detach), nil
}

func deleteAccountVault(dir string, commit func() error) error {
	registry := &Manager{dir: filepath.Dir(filepath.Dir(dir))}
	unlock, err := registry.lockAccountRegistry()
	if err != nil {
		return err
	}
	defer unlock()
	return deleteAccountVaultLocked(dir, commit)
}

func deleteAccountVaultLocked(dir string, commit func() error) error {
	id := filepath.Base(dir)
	if !accountIDPattern.MatchString(id) {
		return errors.New("invalid Antigravity account ID")
	}
	pins, err := windowsVaultParent(dir)
	if err != nil {
		return err
	}
	defer windowsCloseFiles(pins)
	if err := recoverWindowsAccountLocked(filepath.Dir(dir), id); err != nil {
		return err
	}
	if err := safefile.CheckPrivateDir(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return commit() // a never-mounted account has no files
		}
		return err
	}
	lease, err := windowsVaultLock(filepath.Join(dir, ".lease.lock"))
	if err != nil {
		return err
	}
	if err = lease.Close(); err != nil {
		return err
	}
	tomb, err := safefile.CreatePrivateDir(filepath.Dir(dir), ".deleting-"+id+"-")
	if err != nil {
		return err
	}
	if err = os.Remove(tomb); err != nil {
		return err
	}
	if err = os.Rename(dir, tomb); err != nil {
		return fmt.Errorf("%w: %v", errWindowsVaultOccupied, err)
	}
	if err = commit(); err != nil {
		return errors.Join(err, os.Rename(tomb, dir))
	}
	go cleanWindowsTombstone(tomb)
	return nil
}

func cleanWindowsTombstone(tomb string) {
	pins, err := windowsVaultParent(tomb)
	if err != nil {
		return
	}
	defer windowsCloseFiles(pins)
	if safefile.CheckPrivateDir(tomb) == nil {
		_ = windowsRemoveAccountTree(tomb)
	}
}

// A registered account with a tombstone has not committed its deletion. If
// recovery cannot unambiguously restore the original, never mint a new HOME.
func recoverWindowsAccountLocked(parent, id string) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	var tomb string
	for _, entry := range entries {
		match := deletingWindowsAccount.FindStringSubmatch(entry.Name())
		if match == nil || match[1] != id {
			continue
		}
		if tomb != "" {
			return errors.New("multiple pending Antigravity account directories require recovery")
		}
		tomb = filepath.Join(parent, entry.Name())
	}
	if tomb == "" {
		return nil
	}
	dir := filepath.Join(parent, id)
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return errors.New("pending Antigravity account directory conflicts with existing storage")
	}
	if err := safefile.CheckPrivateDir(tomb); err != nil {
		return err
	}
	return os.Rename(tomb, dir)
}

func (m *Manager) recoverDeletedAccounts() {
	parent := filepath.Join(m.dir, "accounts")
	if safefile.CheckPrivateDir(parent) != nil {
		return
	}
	unlock, err := m.lockAccountRegistry()
	if err != nil {
		return
	}
	defer unlock()
	pins, err := windowsVaultParent(filepath.Join(parent, "placeholder"))
	if err != nil {
		return
	}
	defer windowsCloseFiles(pins)
	list, err := m.listLocked()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, entry := range entries {
		match := deletingWindowsAccount.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		if list.contains(match[1]) {
			_ = recoverWindowsAccountLocked(parent, match[1]) // a later open also retries or fails closed
		} else {
			go cleanWindowsTombstone(filepath.Join(parent, entry.Name()))
		}
	}
}

const forceFileTokenEnv = "AGY_CLI_FORCE_FILE_TOKEN_STORAGE"

func windowsAccountHome(home string) (windowsLeaseHome, error) {
	value, _ := windowsVaultHomes.Load(strings.ToLower(home))
	wanted, ok := value.(windowsLeaseHome)
	f, current, err := windowsOpenPath(home, true, windows.FILE_READ_ATTRIBUTES, windowsVaultShare)
	if f != nil {
		defer f.Close()
	}
	if !ok || err != nil || current != wanted.id || safefile.CheckPrivateDir(home) != nil {
		return windowsLeaseHome{}, errors.New("Antigravity requires a live private account lease")
	}
	return wanted, nil
}

func isolateUsageCommand(cmd *exec.Cmd, home, usageHome string) error {
	if !quotaInvocation(cmd) || cmd.Dir != usageHome {
		return errQuotaIsolation
	}
	if lease, err := windowsAccountHome(home); err != nil || lease.native {
		return errQuotaIsolation
	}
	tmp, err := quotaTempPath(home, usageHome)
	if err != nil {
		return err
	}
	volume := filepath.VolumeName(usageHome)
	cmd.Env = append(quotaEnv(cmd.Environ(), tmp, true), forceFileTokenEnv+"=1",
		"HOME="+usageHome, "USERPROFILE="+usageHome, "HOMEDRIVE="+volume, "HOMEPATH="+strings.TrimPrefix(usageHome, volume),
		"APPDATA="+filepath.Join(usageHome, "AppData", "Roaming"), "LOCALAPPDATA="+filepath.Join(usageHome, "AppData", "Local"))
	return nil
}

func isolateAccountCommand(cmd *exec.Cmd, home string) error {
	if !filepath.IsAbs(cmd.Path) || len(cmd.Args) < 2 {
		return errors.New("Antigravity requires an absolute executable path")
	}
	lease, err := windowsAccountHome(home)
	if err != nil {
		return err
	}
	profile, appDir := accountProfilePaths(home, lease.native)
	var seenProfile, seenAppDir bool
	for i, arg := range cmd.Args[1:] {
		name, _, inline := strings.Cut(arg, "=")
		switch strings.ToLower(name) {
		case "--gemini-dir":
			if seenProfile || inline || arg != "--gemini-dir" || i+2 >= len(cmd.Args) || !strings.EqualFold(cmd.Args[i+2], profile) {
				return errors.New("Antigravity --gemini-dir must be the private account profile")
			}
			seenProfile = true
		case "--app-data-dir":
			if seenAppDir || inline || arg != "--app-data-dir" || i+2 >= len(cmd.Args) || cmd.Args[i+2] != appDir {
				return errors.New("Antigravity requires the fixed account app data directory")
			}
			seenAppDir = true
		}
	}
	if !seenProfile || !seenAppDir || safefile.CheckPrivateDir(profile) != nil || safefile.CheckPrivateDir(filepath.Join(profile, appDir)) != nil {
		return errors.New("Antigravity requires a private account profile")
	}
	cmd.Env, err = windowsAccountEnvironment(cmd.Env, home, profile)
	if err == nil && lease.native {
		cmd.Env = windowsNativeEnvironment(cmd.Env, home, profile)
	}
	return err
}

func windowsAccountEnvironment(base []string, home, profile string) ([]string, error) {
	if base == nil {
		base = os.Environ()
	}
	tmpRoot, temp := filepath.Join(home, "tmp"), ""
	seen := map[string]bool{}
	env := make([]string, 0, len(base)+7)
	// Last value wins, matching Windows os/exec deduplication. Preserve drive
	// pseudo-environment entries (=C:=...) and native tool configuration.
	for i := len(base) - 1; i >= 0; i-- {
		entry := base[i]
		at := strings.IndexByte(entry, '=')
		if at == 0 {
			at = strings.IndexByte(entry[1:], '=') + 1
		}
		if at <= 0 || strings.ContainsRune(entry, 0) {
			return nil, errors.New("invalid Antigravity account environment")
		}
		key := strings.ToUpper(entry[:at])
		if seen[key] {
			continue
		}
		seen[key] = true
		switch key {
		case "TMPDIR":
			temp = entry[at+1:]
			continue
		case "TMP", "TEMP", "NO_COLOR", "SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY":
			continue
		}
		if !removedEnv[key] && !strings.HasPrefix(key, "GOOGLE_") && !strings.HasPrefix(key, "GEMINI_") && !strings.HasPrefix(key, "BOTSTEAM_") {
			env = append(env, entry)
		}
	}
	// The launchers supply a private direct child of tmp for this invocation.
	if !filepath.IsAbs(temp) || !strings.EqualFold(filepath.Clean(temp), temp) || !strings.EqualFold(filepath.Dir(temp), tmpRoot) ||
		safefile.CheckPrivateDir(tmpRoot) != nil || safefile.CheckPrivateDir(temp) != nil {
		return nil, errors.New("Antigravity requires a private per-process temporary directory")
	}
	return append(env, forceFileTokenEnv+"=1", "GEMINI_HOME="+profile, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TMPDIR="+temp, "TMP="+temp, "TEMP="+temp, "NO_COLOR=1"), nil
}
