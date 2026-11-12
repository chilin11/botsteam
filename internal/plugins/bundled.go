package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// BundledIndexName is written by cmd/plugin-assets next to the packages and
// lists exactly what this app build ships. Only listed packages, and only
// their manifest, README and listed executable, are ever copied.
const BundledIndexName = "bundled.json"

type BundledPackage struct {
	ID      string `json:"id"`
	Command string `json:"command"`
	// Kind is "official" (maintained with the app) or "example".
	Kind string `json:"kind"`
}
type BundledIndex struct {
	Version  int              `json:"version"`
	Packages []BundledPackage `json:"packages"`
}
type bundledPackage struct {
	BundledPackage
	digest  string
	version string
}

func readBundledIndex(source string) ([]BundledPackage, error) {
	path := filepath.Join(source, BundledIndexName)
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return nil, errors.New("bundled index must be a regular file <=64 KiB")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var index BundledIndex
	if err := decoder.Decode(&index); err != nil {
		return nil, fmt.Errorf("invalid bundled index: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF || index.Version != 1 || len(index.Packages) > 64 {
		return nil, errors.New("invalid bundled index version/size")
	}
	seen := map[string]bool{}
	for _, pkg := range index.Packages {
		if !validID.MatchString(pkg.ID) || seen[pkg.ID] || pkg.Kind != "official" && pkg.Kind != "example" {
			return nil, fmt.Errorf("invalid bundled index entry %q", pkg.ID)
		}
		if pkg.Command == "" || pkg.Command != filepath.Base(pkg.Command) || strings.HasPrefix(pkg.Command, ".") || pkg.Command == "plugin.json" || pkg.Command == "README.md" {
			return nil, fmt.Errorf("invalid bundled command for %q", pkg.ID)
		}
		seen[pkg.ID] = true
	}
	return index.Packages, nil
}

// bundledDirs resolves both directories. ok is false when there is nothing to
// do: no bundled source, or source and destination are the same directory.
func bundledDirs(source, destination string) (src, dst string, ok bool, err error) {
	if src, err = filepath.Abs(source); err != nil {
		return "", "", false, err
	}
	if dst, err = filepath.Abs(destination); err != nil {
		return "", "", false, err
	}
	if src == dst {
		return src, dst, false, nil
	}
	st, err := os.Lstat(src)
	if os.IsNotExist(err) {
		return src, dst, false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", "", false, errors.New("bundled source must be a real directory")
	}
	if a, e := filepath.EvalSymlinks(src); e == nil {
		if b, e := filepath.EvalSymlinks(dst); e == nil && a == b {
			return src, dst, false, nil
		}
	}
	return src, dst, true, nil
}

// InstallBundled installs missing bundled packages only. Existing packages and
// consent belong to the user: nothing is replaced and enabled.json is never
// written here. Replacing an installed copy is the explicit UpdateBundled.
func InstallBundled(source, destination string) error {
	src, dst, ok, err := bundledDirs(source, destination)
	if err != nil || !ok {
		return err
	}
	packages, err := readBundledIndex(src)
	if err != nil || len(packages) == 0 {
		return err
	}
	if err := os.MkdirAll(dst, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("plugin destination must be a real directory")
	}
	var failures []error
	for _, pkg := range packages {
		if err := installBundledPackage(src, dst, pkg); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", pkg.ID, err))
		}
	}
	return errors.Join(failures...)
}

func installBundledPackage(source, destination string, pkg BundledPackage) error {
	target := filepath.Join(destination, pkg.ID)
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	stage, staged, _, err := stageBundled(source, destination, pkg)
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Recheck before publication; never replace an existing custom/invalid package.
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(staged, target)
}

// stageBundled copies one bundled package into a private directory below
// destination and validates it there, so that discovery never sees a partial
// package and the staged copy has the correct package ID. The caller removes
// stage.
func stageBundled(source, destination string, pkg BundledPackage) (stage, staged string, info Info, err error) {
	source = filepath.Join(source, pkg.ID)
	st, err := os.Lstat(source)
	if err != nil {
		return "", "", info, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", "", info, errors.New("package must be a real directory")
	}
	if stage, err = os.MkdirTemp(destination, ".bundled-"); err != nil {
		return "", "", info, err
	}
	// A failing return clears the named result first, so keep the path here.
	created := stage
	defer func() {
		if err != nil {
			os.RemoveAll(created)
		}
	}()
	staged = filepath.Join(stage, pkg.ID)
	if err = os.Mkdir(staged, 0700); err != nil {
		return "", "", info, err
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		return "", "", info, err
	}
	for _, entry := range entries {
		limit := int64(256 << 20)
		switch entry.Name() {
		case "plugin.json", "README.md":
			limit = 64 << 10
		case pkg.Command:
		default:
			return "", "", info, fmt.Errorf("unexpected package file %q", entry.Name())
		}
		if err = copyBundledFile(filepath.Join(source, entry.Name()), filepath.Join(staged, entry.Name()), limit); err != nil {
			return "", "", info, err
		}
	}
	if info, err = (&Manager{}).inspect(staged); err != nil {
		return "", "", info, err
	}
	if info.Command != pkg.Command {
		err = errors.New("manifest command differs from the bundled index")
		return "", "", info, err
	}
	return stage, staged, info, nil
}

func copyBundledFile(source, destination string, limit int64) error {
	st, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return fmt.Errorf("%s must be regular and <= %d bytes", filepath.Base(source), limit)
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

// SetBundled records what this app build ships, so the workbench can label
// bundled packages and offer an explicit update. It installs and replaces
// nothing. A package that fails inspection is simply not offered.
func (m *Manager) SetBundled(source string) error {
	src, _, ok, err := bundledDirs(source, m.root)
	if err != nil || !ok {
		return err
	}
	packages, err := readBundledIndex(src)
	if err != nil {
		return err
	}
	shipped := map[string]bundledPackage{}
	var failures []error
	for _, pkg := range packages {
		info, err := m.inspect(filepath.Join(src, pkg.ID))
		if err != nil || info.Command != pkg.Command {
			failures = append(failures, fmt.Errorf("%s: invalid bundled package", pkg.ID))
			continue
		}
		shipped[pkg.ID] = bundledPackage{BundledPackage: pkg, digest: info.Digest, version: info.Version}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bundledSource, m.bundled = src, shipped
	if err := m.reloadLocked(); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// UpdateBundled replaces one installed package with the copy shipped in this
// app build. It runs only on an explicit user action in the workbench. A
// package that was enabled stays enabled: that same action is the consent to
// the replacement, which comes from the app the user installed. Calls still
// waiting on the old package fail closed on their digest recheck.
func (m *Manager) UpdateBundled(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	shipped, ok := m.bundled[id]
	if !ok {
		return errors.New("this app build ships no package with that id")
	}
	wasEnabled := m.plugins[id].Enabled
	stage, staged, info, err := stageBundled(m.bundledSource, m.root, shipped.BundledPackage)
	if err != nil {
		return err
	}
	cleanStage := true
	defer func() {
		if cleanStage {
			_ = os.RemoveAll(stage)
		}
	}()
	if info.Digest != shipped.digest {
		return errors.New("bundled package changed since startup; restart the app first")
	}
	target, previous := filepath.Join(m.root, id), filepath.Join(stage, "previous")
	hadPrevious := false
	if _, err := os.Lstat(target); err == nil {
		if err := os.Rename(target, previous); err != nil {
			return err
		}
		hadPrevious = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		if hadPrevious {
			if rollbackErr := os.Rename(previous, target); rollbackErr != nil {
				cleanStage = false // retain the only recoverable previous copy
				return fmt.Errorf("plugin replacement failed (%v); recovery copy retained at %s: %w", err, previous, rollbackErr)
			}
		}
		return err
	}
	next := maps.Clone(m.enabled)
	if wasEnabled {
		next[id] = info.Digest
	} else {
		delete(next, id)
	}
	saveErr := m.saveEnabledLocked(next)
	if err := m.reloadLocked(); err != nil {
		return err
	}
	if saveErr != nil {
		// The stale digest in enabled.json no longer matches: disabled, not unsafe.
		return fmt.Errorf("package updated, but its enabled state could not be saved: %w", saveErr)
	}
	return nil
}
