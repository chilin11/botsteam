package remotessh

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
)

// Only the final component may be created, after the connection's explicit
// installation consent. Existing paths are inspected, never chmod-repaired.
type installBaseFS interface {
	RealPath(string) (string, error)
	Lstat(string) (os.FileInfo, error)
	Mkdir(string) error
	Chmod(string, os.FileMode) error
}

func inspectInstallBase(fs installBaseFS, base string) (missing bool, err error) {
	if base == "/" || !strings.HasPrefix(base, "/") || path.Clean(base) != base {
		return false, errors.New("canonical private install directory required")
	}
	current := "/"
	components := strings.Split(strings.TrimPrefix(base, "/"), "/")
	for index, component := range components {
		current = path.Join(current, component)
		st, e := fs.Lstat(current)
		if os.IsNotExist(e) && index == len(components)-1 {
			parent := path.Dir(base)
			canonical, e := fs.RealPath(parent)
			if e != nil || canonical != parent {
				return false, errors.New("SFTP install parent is not canonical")
			}
			parentInfo, e := fs.Lstat(parent)
			if e != nil || !parentInfo.IsDir() || parentInfo.Mode().Perm()&0022 != 0 {
				return false, errors.New("private install parent must not be writable by other accounts")
			}
			return true, nil
		}
		if e != nil {
			return false, fmt.Errorf("private install ancestor unavailable: %w", e)
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return false, errors.New("SFTP install ancestor is link/special")
		}
		if index == len(components)-1 && st.Mode().Perm()&0077 != 0 {
			return false, errors.New("private_install_base_required: Unix mode must exclude group/other")
		}
	}
	canonical, e := fs.RealPath(base)
	if e != nil || canonical != base {
		return false, errors.New("SFTP install path is not canonical; explicit mapping required")
	}
	return false, nil
}

// hasEarlierRelease reports whether the private install directory already
// contains a different helper release directory (a plain directory, never a
// link). That is evidence of an earlier, user-approved install on this host.
func hasEarlierRelease(fs interface {
	ReadDir(string) ([]os.FileInfo, error)
}, base, leaf string) bool {
	entries, err := fs.ReadDir(base)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if name := entry.Name(); name != leaf && strings.HasPrefix(name, "release-") && entry.IsDir() && entry.Mode()&os.ModeSymlink == 0 {
			return true
		}
	}
	return false
}

func createInstallBase(fs installBaseFS, base string) error {
	missing, err := inspectInstallBase(fs, base)
	if err != nil {
		return err
	}
	if !missing {
		// Do not adopt a path that appeared while the user was approving.
		return errors.New("install directory appeared after approval; reconnect to verify it")
	}
	if err = fs.Mkdir(base); err != nil {
		return err
	}
	if err = fs.Chmod(base, 0700); err != nil {
		return err
	}
	missing, err = inspectInstallBase(fs, base)
	if err != nil {
		return err
	}
	if missing {
		return errors.New("created private install directory disappeared")
	}
	return nil
}
