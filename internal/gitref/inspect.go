package gitref

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/permissions"
	"botsteam/internal/safefile"
)

var (
	ErrGitUnavailable     = errors.New("git executable unavailable")
	ErrInspectOptions     = errors.New("invalid git inspection options")
	ErrInspectUnavailable = errors.New("git inspection unavailable")
)

type InspectOptions struct {
	Include   []string          `json:"include,omitempty"`
	Limit     int               `json:"limit,omitempty"`
	AllowPath func(string) bool `json:"-"`
}

type InspectResult struct {
	WorkspaceKind string          `json:"workspace_kind"`
	Head          string          `json:"head,omitempty"`
	Branch        string          `json:"branch,omitempty"`
	Detached      bool            `json:"detached"`
	Staged        []string        `json:"staged,omitempty"`
	Unstaged      []string        `json:"unstaged,omitempty"`
	Untracked     []string        `json:"untracked,omitempty"`
	DiffStat      []InspectStat   `json:"diff_stat,omitempty"`
	RecentCommits []InspectCommit `json:"recent_commits,omitempty"`
	Files         []InspectFile   `json:"files,omitempty"`
	Incomplete    bool            `json:"incomplete"`
}

type InspectFile struct {
	Path        string `json:"path"`
	Index       string `json:"index,omitempty"`
	Worktree    string `json:"worktree,omitempty"`
	Untracked   bool   `json:"untracked,omitempty"`
	Attribution string `json:"attribution"`
}

type InspectStat struct {
	Path      string `json:"path"`
	Staged    bool   `json:"staged"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
}

type InspectCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

var inspectSections = [...]string{"branch", "status", "diff_stat", "recent_commits", "untracked"}

func (o InspectOptions) Validate() error {
	if o.Limit < 0 || o.Limit > 20 || len(o.Include) > len(inspectSections) {
		return ErrInspectOptions
	}
	seen := make(map[string]bool)
	for _, key := range o.Include {
		if seen[key] || !slices.Contains(inspectSections[:], key) {
			return ErrInspectOptions
		}
		seen[key] = true
	}
	return nil
}

// Inspect accepts a host-bound checkout root, never a model-selected working directory.
// Empty Include requests all sections. Limit bounds recent commits, not file counts.
func Inspect(ctx context.Context, root string, opts InspectOptions) (InspectResult, error) {
	if err := opts.Validate(); err != nil {
		return InspectResult{}, err
	}
	if ctx.Err() != nil {
		return InspectResult{}, ctx.Err()
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return InspectResult{}, ErrInspectUnavailable
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return InspectResult{}, ErrInspectUnavailable
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return InspectResult{}, ErrInspectUnavailable
	}
	marker, err := os.Lstat(filepath.Join(root, ".git"))
	if os.IsNotExist(err) {
		return InspectResult{WorkspaceKind: "not_git"}, nil
	}
	if err != nil || !(marker.IsDir() || marker.Mode().IsRegular() && marker.Size() <= 4096) {
		return InspectResult{}, ErrInspectUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if opts.Limit == 0 {
		opts.Limit = 5
	}
	if len(opts.Include) == 0 {
		opts.Include = inspectSections[:]
	}
	want := make(map[string]bool)
	for _, name := range opts.Include {
		want[name] = true
	}
	res, err := inspectCheckout(ctx, root, opts, want)
	if ctx.Err() != nil {
		return InspectResult{}, ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return InspectResult{}, ErrGitUnavailable
	}
	if err != nil {
		return InspectResult{}, ErrInspectUnavailable
	}
	return res, nil
}

func inspectCheckout(ctx context.Context, root string, opts InspectOptions, want map[string]bool) (InspectResult, error) {
	var res InspectResult
	raw, err := ManagedGit(ctx, root, nil, 16384, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--verify", "--quiet", "HEAD")
	var exit *exec.ExitError
	unborn := errors.As(err, &exit) && exit.ExitCode() == 1
	if unborn {
		raw = append(raw, '\n')
	} else if err != nil {
		return res, err
	}
	st, gitDir, err := parseCheckoutHead(root, raw, unborn)
	if err != nil {
		return res, err
	}
	head, ref, _ := strings.Cut(st.Head, ":")
	if !unborn && len(head) != 40 {
		return res, ErrBadRef
	}
	res.WorkspaceKind = "normal"
	if st.Linked {
		res.WorkspaceKind = "worktree"
	}
	if unborn {
		res.WorkspaceKind = "unborn"
	}
	if want["branch"] {
		res.Head, res.Detached = head, st.Detached
		if !st.Detached {
			res.Branch = inspectText(strings.TrimPrefix(ref, "ref: refs/heads/"))
		}
	}
	if len(want) == 1 && want["branch"] {
		return res, nil
	}
	if want["status"] || want["untracked"] || want["diff_stat"] {
		// Local content conversions and sparse checkouts cannot be faithfully
		// reproduced by the isolated view. Never pass configuration values on.
		keys, e := ManagedGit(ctx, root, nil, maxOutputBytes, "config", "--null", "--name-only", "--list")
		if e != nil {
			return res, e
		}
		for key := range strings.SplitSeq(string(keys), "\x00") {
			if strings.HasPrefix(key, "filter.") || key == "core.autocrlf" || key == "core.sparsecheckout" || key == "core.eol" {
				res.Incomplete = true
				break
			}
		}
	}

	// A preflight filter check alone races .git/config changes. Only the private
	// gitdir is visible to commands which consult attributes or read worktree data.
	scratch, err := safefile.CreatePrivateDir(os.TempDir(), "git-inspect-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(scratch)
	if err = os.Mkdir(filepath.Join(scratch, "refs"), 0700); err != nil {
		return res, err
	}
	if unborn {
		head = "ref: refs/heads/unborn"
	}
	if err = os.WriteFile(filepath.Join(scratch, "HEAD"), []byte(head+"\n"), 0600); err != nil {
		return res, err
	}
	objects := filepath.Join(st.CommonDir, "objects")
	if fi, e := os.Lstat(objects); e != nil || !fi.IsDir() {
		return res, ErrNotGit
	}
	if err = prepareInspectFiles(gitDir, st.CommonDir, scratch); err != nil {
		return res, err
	}
	flags := []string{"--git-dir=" + scratch, "--work-tree=" + root, "-c", "diff.autoRefreshIndex=false", "-c", "core.excludesFile=" + os.DevNull}
	run := func(args ...string) []byte {
		data, e := managedPlumbing(ctx, root, nil, maxOutputBytes, "", 0, objects, append(flags, args...)...)
		if e != nil {
			res.Incomplete = true
			return nil
		}
		return data
	}
	view := inspectView{result: &res, root: root, allow: opts.AllowPath, files: make(map[string]int)}
	if want["status"] || want["untracked"] {
		untracked := "-uno"
		if want["untracked"] {
			untracked = "-uall"
		}
		data := run("status", "--porcelain=v1", "-z", untracked, "--no-renames", "--ignore-submodules=all", "--")
		view.status(data, want)
	}
	if want["diff_stat"] {
		for _, staged := range []bool{true, false} {
			args := []string{"diff", "--numstat", "-z", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=all"}
			if staged {
				args = append(args, "--cached")
			}
			view.stats(run(append(args, "--")...), staged)
		}
	}
	if want["recent_commits"] && !unborn {
		data := run("log", "--no-show-signature", "--no-ext-diff", "--no-textconv", "-n", strconv.Itoa(opts.Limit), "-z", "--format=%H%x00%s", "HEAD", "--")
		for len(data) > 0 && len(res.RecentCommits) < opts.Limit {
			oid, rest, ok := bytes.Cut(data, []byte{0})
			subject, tail, end := bytes.Cut(rest, []byte{0})
			if !ok || !end || len(oid) != 40 || !safeCommit.Match(oid) {
				res.Incomplete = true
				break
			}
			text := inspectText(string(subject))
			if utf8.RuneCount(subject) > 160 {
				res.Incomplete = true
			}
			res.RecentCommits = append(res.RecentCommits, InspectCommit{SHA: string(oid), Subject: text})
			data = tail
		}
		if len(data) > 0 {
			res.Incomplete = true
		}
	}
	return res, nil
}

func prepareInspectFiles(gitDir, common, scratch string) error {
	if err := os.Mkdir(filepath.Join(scratch, "info"), 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(filepath.Join(common, "info")); !os.IsNotExist(err) && (err != nil || !info.IsDir()) {
		return ErrNotGit
	}
	for _, name := range []string{"info/exclude", "info/attributes", "shallow"} {
		if err := copyInspectFile(common, scratch, name, maxOutputBytes); err != nil {
			return err
		}
	}
	return copyInspectFile(gitDir, scratch, "index", 128<<20)
}

func copyInspectFile(dir, scratch, name string, limit int64) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := safefile.OpenRegular(root, filepath.FromSlash(name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > limit {
		return ErrTooLarge
	}
	dest := filepath.Join(scratch, name)
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(file, limit+1))
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if n != info.Size() {
		return ErrInspectUnavailable
	}
	// Git uses the index mtime to detect racy-clean files.
	return os.Chtimes(dest, info.ModTime(), info.ModTime())
}

var inspectSecret = regexp.MustCompile(`(?i)(://|\b(?:token|passwd|key|secret|password|authorization|api[_-]?key)\s*[:=]|\b(?:gh[pousr]_|github_pat_|glpat-|xox[baprs]-|AKIA)[a-z0-9_-]{8,})`)

func inspectText(text string) string {
	text = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, text)
	if len(text) > 8192 || inspectSecret.MatchString(text) {
		return "[redacted]"
	}
	return permissions.SafeText(strings.Join(strings.Fields(text), " "), 160)
}

type inspectView struct {
	result    *InspectResult
	root      string
	allow     func(string) bool
	files     map[string]int
	pathBytes int
}

func (v *inspectView) file(name string) *InspectFile {
	if i, ok := v.files[name]; ok {
		return &v.result.Files[i]
	}
	if len(v.files) >= 256 || len(name) > 1024 || v.pathBytes+len(name) > 8192 || !v.allowed(name) {
		v.result.Incomplete = true
		return nil
	}
	v.pathBytes += len(name)
	v.files[name] = len(v.result.Files)
	v.result.Files = append(v.result.Files, InspectFile{Path: name, Attribution: "unknown"})
	return &v.result.Files[v.files[name]]
}

func (v *inspectView) allowed(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, `\`) || !filepath.IsLocal(name) || permissions.ClassifyPath(name) != permissions.PathNormal {
		return false
	}
	if v.allow != nil && !v.allow(name) {
		return false
	}
	p := v.root
	for part := range strings.SplitSeq(name, "/") {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return true // Deletions have no live inode.
		}
		if err != nil || !(fi.Mode().IsRegular() || fi.IsDir()) {
			return false
		}
		if !fi.IsDir() {
			return p == filepath.Join(v.root, name)
		}
	}
	return false
}

func (v *inspectView) status(data []byte, want map[string]bool) {
	for len(data) > 0 {
		record, rest, ok := bytes.Cut(data, []byte{0})
		data = rest
		if !ok || len(record) < 4 || record[2] != ' ' {
			v.result.Incomplete = true
			return
		}
		untracked := string(record[:2]) == "??"
		if untracked && !want["untracked"] || !untracked && !want["status"] {
			continue
		}
		if !untracked && (!strings.ContainsRune(" MADTU", rune(record[0])) || !strings.ContainsRune(" MADTU", rune(record[1]))) {
			v.result.Incomplete = true
			return
		}
		name := string(record[3:])
		f := v.file(name)
		if f == nil {
			continue
		}
		if untracked {
			f.Untracked = true
			v.result.Untracked = append(v.result.Untracked, name)
			continue
		}
		if record[0] != ' ' {
			f.Index = string(record[:1])
			v.result.Staged = append(v.result.Staged, name)
		}
		if record[1] != ' ' {
			f.Worktree = string(record[1:2])
			v.result.Unstaged = append(v.result.Unstaged, name)
		}
	}
}

func (v *inspectView) stats(data []byte, staged bool) {
	for len(data) > 0 {
		record, rest, ok := bytes.Cut(data, []byte{0})
		if !ok {
			v.result.Incomplete = true
			return
		}
		data = rest
		add, tail, a := strings.Cut(string(record), "\t")
		del, name, d := strings.Cut(tail, "\t")
		if !a || !d {
			v.result.Incomplete = true
			return
		}
		stat := InspectStat{Path: name, Staged: staged, Binary: add == "-" && del == "-"}
		if !stat.Binary {
			var e1, e2 error
			stat.Additions, e1 = strconv.Atoi(add)
			stat.Deletions, e2 = strconv.Atoi(del)
			if e1 != nil || e2 != nil || stat.Additions < 0 || stat.Deletions < 0 {
				v.result.Incomplete = true
				return
			}
		}
		if v.file(name) != nil {
			v.result.DiffStat = append(v.result.DiffStat, stat)
		}
	}
}
