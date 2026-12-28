// Package patch parses and plans text changes without accessing the filesystem.
// Executors must authorize Paths, reject links, special files and identity aliases,
// and recheck snapshots under their publication locks.
package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
)

const (
	MaxPatchBytes = 128 << 10
	MaxFileBytes  = 512 << 10
	MaxPaths      = 8
	Missing       = "missing"
)

type Code string

func (c Code) Error() string { return string(c) }

const (
	ErrSyntax    Code = "invalid_patch"
	ErrLimit     Code = "patch_limit"
	ErrPath      Code = "invalid_path"
	ErrConflict  Code = "path_conflict"
	ErrExpected  Code = "invalid_expected_versions"
	ErrSnapshot  Code = "snapshot_required"
	ErrVersion   Code = "version_mismatch"
	ErrText      Code = "invalid_text"
	ErrNotFound  Code = "context_not_found"
	ErrAmbiguous Code = "ambiguous_context"
)

type ExpectedVersion struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

type Snapshot struct {
	Exists  bool
	Content string `json:"-"`
}

type Kind string

const (
	Add    Kind = "add"
	Update Kind = "update"
	Delete Kind = "delete"
	Move   Kind = "move"
)

// Operation has no OldPath for Add and no NewPath for Delete.
type Operation struct {
	Kind             Kind
	OldPath, NewPath string
	Content          string `json:"-"`
}

type change struct {
	Operation
	hunks []hunk
}

func (c change) key() string {
	if c.Kind == Add {
		return c.NewPath
	}
	return c.OldPath
}

type Patch struct {
	changes  []change
	versions map[string]string
}

// Paths includes both sides of moves in global claim order.
func (p *Patch) Paths() []string {
	paths := make([]string, 0, len(p.versions))
	for name := range p.versions {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	return paths
}

func validatePath(name string) error {
	if name == "." || len(name) > 4096 || !fs.ValidPath(name) || strings.ContainsAny(name, `\:*?"<>|`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return ErrPath
	}
	for _, part := range strings.Split(name, "/") {
		if len(part) > 255 || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") {
			return ErrPath
		}
		stem, _, _ := strings.Cut(part, ".")
		switch strings.ToUpper(strings.TrimSpace(stem)) {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return ErrPath
		}
		if len(stem) >= 4 && (strings.EqualFold(stem[:3], "com") || strings.EqualFold(stem[:3], "lpt")) && utf8.RuneCountInString(stem[3:]) == 1 && strings.Contains("0123456789¹²³", stem[3:]) {
			return ErrPath
		}
	}
	switch strings.ToLower(path.Base(name)) {
	case "agents.md", "agents.override.md", "system.md", "append_system.md", "claude.md", "skill.md":
		return ErrPath
	}
	if permissions.ClassifyPath(name) != permissions.PathNormal {
		return ErrPath
	}
	return nil
}

func (p *Patch) register(name string, missing bool) error {
	if err := validatePath(name); err != nil {
		return err
	}
	for prev := range p.versions {
		a, b := strings.ToLower(prev), strings.ToLower(name)
		if strings.EqualFold(prev, name) || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/") {
			return ErrConflict
		}
	}
	if len(p.versions) >= MaxPaths {
		return ErrLimit
	}
	p.versions[name] = ""
	if missing {
		p.versions[name] = Missing
	}
	return nil
}

func (p *Patch) bind(expected []ExpectedVersion) error {
	if len(expected) != len(p.versions) {
		return ErrExpected
	}
	seen := make(map[string]bool)
	for _, e := range expected {
		want, ok := p.versions[e.Path]
		if !ok || seen[e.Path] {
			return ErrExpected
		}
		seen[e.Path] = true
		if want == Missing {
			if e.Version != Missing {
				return ErrExpected
			}
		} else {
			if len(e.Version) != sha256.Size*2 || strings.ToLower(e.Version) != e.Version {
				return ErrExpected
			}
			if _, err := hex.DecodeString(e.Version); err != nil {
				return ErrExpected
			}
			p.versions[e.Path] = e.Version
		}
	}
	return nil
}

func checkText(s string) error {
	if len(s) > MaxFileBytes {
		return ErrLimit
	}
	if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return ErrText
	}
	return nil
}

// Plan requires explicit snapshots, including Exists:false for absent targets.
// On error no operations are returned. Order is by source path (target for Add).
func (p *Patch) Plan(files map[string]Snapshot) ([]Operation, error) {
	ops, _, err := p.PlanWithPath(files)
	return ops, err
}

// PlanWithPath identifies the first failing validated target without returning
// a fresh version that could be used to overwrite a change without reading it.
func (p *Patch) PlanWithPath(files map[string]Snapshot) ([]Operation, string, error) {
	ops, recheck, err := p.PlanWithRechecks(files)
	return ops, recheck.Path, err
}

type Rechecks struct {
	Path  string   `json:"recheck_path,omitempty"`
	Paths []string `json:"recheck_paths,omitempty"`
}

// PlanWithRechecks collects all stale targets during the existing preflight.
// Never evaluate hunks or return source/version data on a stale snapshot.
func (p *Patch) PlanWithRechecks(files map[string]Snapshot) ([]Operation, Rechecks, error) {
	if len(p.changes) == 0 {
		return nil, Rechecks{}, ErrSyntax
	}
	var stale []string
	for _, name := range p.Paths() {
		f, ok := files[name]
		if !ok {
			return nil, Rechecks{Path: name}, ErrSnapshot
		}
		v := Missing
		if f.Exists {
			if err := checkText(f.Content); err != nil {
				return nil, Rechecks{Path: name}, err
			}
			sum := sha256.Sum256([]byte(f.Content))
			v = hex.EncodeToString(sum[:])
		} else if f.Content != "" {
			return nil, Rechecks{Path: name}, ErrSnapshot
		}
		if v != p.versions[name] {
			stale = append(stale, name)
		}
	}
	if len(stale) > 0 {
		recheck := Rechecks{Path: stale[0]}
		if len(stale) > 1 {
			recheck.Paths = stale
		}
		return nil, recheck, ErrVersion
	}
	ops := make([]Operation, 0, len(p.changes))
	for _, c := range p.changes {
		op := c.Operation
		if c.Kind == Update || c.Kind == Move {
			out, err := c.apply(files[c.OldPath].Content)
			if err != nil {
				return nil, Rechecks{Path: c.OldPath}, err
			}
			op.Content = out
		}
		ops = append(ops, op)
	}
	return ops, Rechecks{}, nil
}
