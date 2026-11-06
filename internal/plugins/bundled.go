package plugins

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// InstallBundled installs missing examples only. Existing packages and consent
// belong to the user: no updates and no writes to enabled.json are performed.
// Delete an installed example directory explicitly to reinstall it next launch.
func InstallBundled(source, destination string) error {
	src, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	dst, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if src == dst {
		return nil
	}
	st, err := os.Lstat(src)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("bundled source must be a real directory")
	}
	if err := os.MkdirAll(dst, 0700); err != nil {
		return err
	}
	st, err = os.Lstat(dst)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("plugin destination must be a real directory")
	}
	if a, e := filepath.EvalSymlinks(src); e == nil {
		if b, e := filepath.EvalSymlinks(dst); e == nil && a == b {
			return nil
		}
	}
	var failures []error
	for _, id := range []string{"example-text", "example-json"} {
		if err := installBundledPackage(src, dst, id); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

func installBundledPackage(source, destination, id string) error {
	target := filepath.Join(destination, id)
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	source = filepath.Join(source, id)
	st, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("package must be a real directory")
	}
	// Stage under a private parent so inspect sees the correct package ID, while
	// Manager discovery cannot see an incomplete package.
	stage, err := os.MkdirTemp(destination, ".bundled-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	pkg := filepath.Join(stage, id)
	if err := os.Mkdir(pkg, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		limit := int64(256 << 20)
		switch entry.Name() {
		case "plugin.json", "README.md":
			limit = 64 << 10
		case "sample-plugin", "sample-plugin.exe":
		default:
			return fmt.Errorf("unexpected package file %q", entry.Name())
		}
		if err := copyBundledFile(filepath.Join(source, entry.Name()), filepath.Join(pkg, entry.Name()), limit); err != nil {
			return err
		}
	}
	if _, err := (&Manager{}).inspect(pkg); err != nil {
		return err
	}
	// Recheck before publication; never replace an existing custom/invalid package.
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(pkg, target)
}

func copyBundledFile(source, destination string, limit int64) error {
	st, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return fmt.Errorf("%s must be regular and <= %d bytes", source, limit)
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm()&0755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if n > limit {
		return errors.New("bundled file exceeds size limit")
	}
	return closeErr
}
