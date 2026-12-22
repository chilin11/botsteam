// Package gitref captures read-only hidden Git Ref snapshots per turn using an
// isolated scratch index (never mutating .git/index, HEAD, stash or branches),
// and serves multi-source Diff views (Turn / Uncommitted / Branch vs Base / Commits).
package gitref

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	RefPrefix      = "refs/botsteam/turns/"
	maxRetainedRef = 64
	maxOutputBytes = 2 << 20 // 2 MiB hard ceiling per git read
	defaultTimeout = 4 * time.Second
)

var (
	safeTaskID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
	safeCommit  = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	ErrNotGit   = errors.New("directory is not inside a Git work tree")
	ErrTooLarge = errors.New("git output exceeded limit")
	ErrBadRef   = errors.New("invalid git reference or task id")
)

type ChangeSummary struct {
	Path      string `json:"path"`
	Status    string `json:"status"` // modified, added, deleted
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

type CommitInfo struct {
	SHA      string `json:"sha"`
	ShortSHA string `json:"short_sha"`
	Subject  string `json:"subject"`
	Author   string `json:"author"`
	Date     string `json:"date"`
}

type SourcesOverview struct {
	IsGit       bool            `json:"is_git"`
	Branch      string          `json:"branch,omitempty"`
	BaseBranch  string          `json:"base_branch,omitempty"`
	HasTurnRef  bool            `json:"has_turn_ref"`
	TurnTaskID  string          `json:"turn_task_id,omitempty"`
	Uncommitted []ChangeSummary `json:"uncommitted"`
	TurnChanges []ChangeSummary `json:"turn_changes"`
	BranchFiles []ChangeSummary `json:"branch_files"`
	Commits     []CommitInfo    `json:"commits"`
}

type boundedBuf struct {
	buf  bytes.Buffer
	left int64
	over bool
}

func (b *boundedBuf) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		b.over = true
		return 0, ErrTooLarge
	}
	b.left -= int64(len(p))
	return b.buf.Write(p)
}

// runGit executes a short-lived git plumbing command with an isolated config
// environment and explicit timeout kill-and-reap (never leaving orphan children).
func runGit(ctx context.Context, dir string, extraEnv []string, limit int64, args ...string) ([]byte, error) {
	return runGitInput(ctx, dir, extraEnv, nil, limit, args...)
}

func runGitInput(ctx context.Context, dir string, extraEnv []string, stdin io.Reader, limit int64, args ...string) ([]byte, error) {
	if limit <= 0 {
		limit = maxOutputBytes
	}
	tctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	fullArgs := append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "--no-replace-objects", "--no-pager"}, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Dir = dir
	cmd.Stdin = stdin
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
		"LC_ALL=C",
	}
	cmd.Env = append(HostGitEnvironment(env), extraEnv...)
	out := &boundedBuf{left: limit}
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &limitedWriter{w: &stderr, n: 8192}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if out.over {
			return nil, ErrTooLarge
		}
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if msg != "" {
				return out.buf.Bytes(), fmt.Errorf("%w: %s", err, msg)
			}
			return out.buf.Bytes(), err
		}
		return out.buf.Bytes(), nil
	case <-tctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return nil, tctx.Err()
	}
}

type limitedWriter struct {
	w io.Writer
	n int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	l.n -= int64(len(p))
	return l.w.Write(p)
}

// IsGitWorkTree reports whether dir sits inside a usable Git working tree.
func IsGitWorkTree(ctx context.Context, dir string) bool {
	if dir == "" {
		return false
	}
	out, err := runGit(ctx, dir, nil, 128, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// IsLinkedWorktree reports whether dir is a linked Git worktree rather than the primary checkout.
func IsLinkedWorktree(ctx context.Context, dir string) bool {
	_, linked := WorktreeStatus(ctx, dir)
	return linked
}

// WorktreeStatus probes membership only once and fails closed on Git errors.
func WorktreeStatus(ctx context.Context, dir string) (isGit, linked bool) {
	if !IsGitWorkTree(ctx, dir) {
		return false, false
	}
	gitDir, err1 := runGit(ctx, dir, nil, 4096, "rev-parse", "--git-dir")
	commonDir, err2 := runGit(ctx, dir, nil, 4096, "rev-parse", "--git-common-dir")
	if err1 != nil || err2 != nil {
		return true, false
	}
	g := filepath.Clean(strings.TrimSpace(string(gitDir)))
	c := filepath.Clean(strings.TrimSpace(string(commonDir)))
	if !filepath.IsAbs(g) {
		g = filepath.Clean(filepath.Join(dir, g))
	}
	if !filepath.IsAbs(c) {
		c = filepath.Clean(filepath.Join(dir, c))
	}
	return true, g != c
}

// CaptureTurnRef writes a read-only hidden tree ref at refs/botsteam/turns/<taskID>/<stage>
// using an isolated temporary GIT_INDEX_FILE so the user's real index and branches are untouched.
func CaptureTurnRef(ctx context.Context, dir, taskID, stage string) (string, error) {
	if !safeTaskID.MatchString(taskID) || (stage != "before" && stage != "after") {
		return "", ErrBadRef
	}
	if !IsGitWorkTree(ctx, dir) {
		return "", ErrNotGit
	}
	ref := RefPrefix + taskID + "/" + stage
	if stage == "before" {
		if existing, ok := ResolveRef(ctx, dir, ref+"^{tree}"); ok {
			return existing, nil
		}
	}
	tmpDir, err := os.MkdirTemp("", "botsteam-gitref-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	scratchIndex := filepath.Join(tmpDir, "index")
	env := []string{"GIT_INDEX_FILE=" + scratchIndex}
	// Seed from HEAD when available, then stage tracked & non-ignored working files into scratchIndex only.
	if _, err := runGit(ctx, dir, env, 1024, "rev-parse", "--verify", "-q", "HEAD^{tree}"); err == nil {
		_, _ = runGit(ctx, dir, env, 1024, "read-tree", "HEAD")
	}
	if _, err := runGit(ctx, dir, env, 65536, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	treeRaw, err := runGit(ctx, dir, env, 256, "write-tree")
	if err != nil {
		return "", err
	}
	treeOID := strings.TrimSpace(string(treeRaw))
	if !safeCommit.MatchString(treeOID) {
		return "", errors.New("unexpected git tree object id")
	}
	// Point the ref at an annotated tag of the tree: the tagger date lets
	// pruning keep the newest turns, and (unlike a commit) a tag of a tree
	// stays out of `git log --all` and history graphs.
	tagBody := fmt.Sprintf("object %s\ntype tree\ntag botsteam-turn\ntagger BotsTeam <botsteam@localhost> %d +0000\n\nBotsTeam turn %s %s\n",
		treeOID, time.Now().Unix(), taskID, stage)
	tagRaw, err := runGitInput(ctx, dir, nil, strings.NewReader(tagBody), 256, "mktag")
	if err != nil {
		return "", err
	}
	tagOID := strings.TrimSpace(string(tagRaw))
	if !safeCommit.MatchString(tagOID) {
		return "", errors.New("unexpected git tag object id")
	}
	args := []string{"update-ref", ref, tagOID}
	if stage == "before" {
		// A concurrent capture may have published the turn's baseline during git add.
		args = append(args, strings.Repeat("0", 40))
	}
	if _, err := runGit(ctx, dir, nil, 1024, args...); err != nil {
		if stage == "before" {
			if existing, ok := ResolveRef(ctx, dir, ref+"^{tree}"); ok {
				return existing, nil
			}
		}
		return "", err
	}
	pruneOldRefs(ctx, dir)
	return treeOID, nil
}

// pruneOldRefs keeps the newest turn refs by tagger date; legacy refs that
// point straight at a tree have no date, sort last and are removed first.
func pruneOldRefs(ctx context.Context, dir string) {
	out, err := runGit(ctx, dir, nil, 1<<20, "for-each-ref", "--sort=-creatordate", "--format=%(refname)", RefPrefix)
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) <= maxRetainedRef*2 {
		return
	}
	for _, ref := range lines[maxRetainedRef*2:] {
		ref = strings.TrimSpace(ref)
		if strings.HasPrefix(ref, RefPrefix) {
			_, _ = runGit(ctx, dir, nil, 512, "update-ref", "-d", ref)
		}
	}
}

// ResolveRef checks whether ref resolves to a valid tree or commit object.
func ResolveRef(ctx context.Context, dir, ref string) (string, bool) {
	out, err := runGit(ctx, dir, nil, 256, "rev-parse", "--verify", "-q", ref)
	if err != nil {
		return "", false
	}
	oid := strings.TrimSpace(string(out))
	return oid, safeCommit.MatchString(oid)
}

func parseDiffNumstat(raw []byte, statusRaw []byte) []ChangeSummary {
	statusByPath := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(statusRaw)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		code := strings.TrimSpace(parts[0])
		p := parts[1]
		switch {
		case strings.HasPrefix(code, "A"):
			statusByPath[p] = "added"
		case strings.HasPrefix(code, "D"):
			statusByPath[p] = "deleted"
		default:
			statusByPath[p] = "modified"
		}
	}
	out := []ChangeSummary{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		add, _ := strconv.Atoi(parts[0])
		del, _ := strconv.Atoi(parts[1])
		p := parts[2]
		st := statusByPath[p]
		if st == "" {
			st = "modified"
		}
		out = append(out, ChangeSummary{Path: p, Status: st, Additions: add, Deletions: del})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// TurnChanges returns the exact file changes between refs/botsteam/turns/<taskID>/before and after.
func TurnChanges(ctx context.Context, dir, taskID string) ([]ChangeSummary, bool, error) {
	if !safeTaskID.MatchString(taskID) {
		return nil, false, ErrBadRef
	}
	beforeRef := RefPrefix + taskID + "/before"
	afterRef := RefPrefix + taskID + "/after"
	beforeOID, okBefore := ResolveRef(ctx, dir, beforeRef+"^{tree}")
	if !okBefore {
		return nil, false, nil
	}
	afterOID, okAfter := ResolveRef(ctx, dir, afterRef+"^{tree}")
	if !okAfter {
		// Task may still be running or interrupted before after-capture; diff beforeRef vs working tree via scratch capture.
		numstat, err := runGit(ctx, dir, nil, maxOutputBytes, "diff", "--numstat", beforeOID)
		if err != nil {
			return nil, true, err
		}
		nameStatus, _ := runGit(ctx, dir, nil, maxOutputBytes, "diff", "--name-status", beforeOID)
		return parseDiffNumstat(numstat, nameStatus), true, nil
	}
	numstat, err := runGit(ctx, dir, nil, maxOutputBytes, "diff-tree", "-r", "--numstat", beforeOID, afterOID)
	if err != nil {
		return nil, true, err
	}
	nameStatus, _ := runGit(ctx, dir, nil, maxOutputBytes, "diff-tree", "-r", "--name-status", beforeOID, afterOID)
	return parseDiffNumstat(numstat, nameStatus), true, nil
}

// DefaultBaseBranch finds a likely base branch (origin/main, main, origin/master, master).
func DefaultBaseBranch(ctx context.Context, dir string) string {
	for _, cand := range []string{"origin/main", "main", "origin/master", "master"} {
		if _, ok := ResolveRef(ctx, dir, cand+"^{commit}"); ok {
			return cand
		}
	}
	return ""
}

// HasRemoteHost reports whether repo ("host/owner/name") is on github.com or on a
// host one of dir's own remotes uses, so a login is never offered to another host.
func HasRemoteHost(ctx context.Context, dir, repo string) bool {
	host, _, _ := strings.Cut(repo, "/")
	if host == "github.com" {
		return true
	}
	out, err := runGit(ctx, dir, nil, 64<<10, "remote", "-v")
	return err == nil && host != "" && (strings.Contains(string(out), "//"+host+"/") || strings.Contains(string(out), "@"+host+":") || strings.Contains(string(out), "@"+host+"/"))
}

// Overview collects multi-source diff metadata (Uncommitted, Turn, Branch vs Base, Recent Commits).
func Overview(ctx context.Context, dir, taskID string) (*SourcesOverview, error) {
	ov := &SourcesOverview{
		Uncommitted: []ChangeSummary{},
		TurnChanges: []ChangeSummary{},
		BranchFiles: []ChangeSummary{},
		Commits:     []CommitInfo{},
	}
	if !IsGitWorkTree(ctx, dir) {
		return ov, nil
	}
	ov.IsGit = true
	if b, err := runGit(ctx, dir, nil, 256, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		ov.Branch = strings.TrimSpace(string(b))
	}
	// Uncommitted (tracked changes vs HEAD + untracked non-ignored files)
	if _, hasHead := ResolveRef(ctx, dir, "HEAD^{commit}"); hasHead {
		if numstat, err := runGit(ctx, dir, nil, maxOutputBytes, "diff", "--numstat", "HEAD"); err == nil {
			ns, _ := runGit(ctx, dir, nil, maxOutputBytes, "diff", "--name-status", "HEAD")
			ov.Uncommitted = parseDiffNumstat(numstat, ns)
		}
	}
	if untracked, err := runGit(ctx, dir, nil, maxOutputBytes, "ls-files", "--others", "--exclude-standard"); err == nil {
		seen := map[string]bool{}
		for _, c := range ov.Uncommitted {
			seen[c.Path] = true
		}
		for _, p := range strings.Split(strings.TrimSpace(string(untracked)), "\n") {
			p = strings.TrimSpace(p)
			if p != "" && !seen[p] {
				ov.Uncommitted = append(ov.Uncommitted, ChangeSummary{Path: p, Status: "added"})
			}
		}
		sort.Slice(ov.Uncommitted, func(i, j int) bool { return ov.Uncommitted[i].Path < ov.Uncommitted[j].Path })
	}
	// Turn ref changes
	if taskID != "" && safeTaskID.MatchString(taskID) {
		if changes, found, err := TurnChanges(ctx, dir, taskID); err == nil && found {
			ov.HasTurnRef = true
			ov.TurnTaskID = taskID
			ov.TurnChanges = changes
		}
	}
	// Branch vs Base
	if base := DefaultBaseBranch(ctx, dir); base != "" {
		ov.BaseBranch = base
		if mb, err := runGit(ctx, dir, nil, 256, "merge-base", "HEAD", base); err == nil {
			mbOID := strings.TrimSpace(string(mb))
			if safeCommit.MatchString(mbOID) {
				if numstat, err := runGit(ctx, dir, nil, maxOutputBytes, "diff", "--numstat", mbOID, "HEAD"); err == nil {
					ns, _ := runGit(ctx, dir, nil, maxOutputBytes, "diff", "--name-status", mbOID, "HEAD")
					ov.BranchFiles = parseDiffNumstat(numstat, ns)
				}
			}
		}
	}
	// Recent commits
	if logRaw, err := runGit(ctx, dir, nil, 65536, "log", "-n", "15", "--format=%H%x1f%h%x1f%s%x1f%an%x1f%aI"); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(logRaw)), "\n") {
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\x1f", 5)
			if len(parts) == 5 {
				ov.Commits = append(ov.Commits, CommitInfo{
					SHA: parts[0], ShortSHA: parts[1], Subject: parts[2], Author: parts[3], Date: parts[4],
				})
			}
		}
	}
	return ov, nil
}

// CommitFiles lists the changed files of one commit.
func CommitFiles(ctx context.Context, dir, sha string) ([]ChangeSummary, error) {
	if !safeCommit.MatchString(sha) {
		return nil, ErrBadRef
	}
	if !IsGitWorkTree(ctx, dir) {
		return nil, ErrNotGit
	}
	numstat, err := runGit(ctx, dir, nil, maxOutputBytes, "diff-tree", "--no-commit-id", "-r", "--root", "--numstat", sha)
	if err != nil {
		return nil, err
	}
	ns, _ := runGit(ctx, dir, nil, maxOutputBytes, "diff-tree", "--no-commit-id", "-r", "--root", "--name-status", sha)
	return parseDiffNumstat(numstat, ns), nil
}

// ReadBlob reads a file blob from a specific tree/commit ref.
func ReadBlob(ctx context.Context, dir, ref, relPath string, maxBytes int64) ([]byte, bool, error) {
	object := ref + ":" + filepath.ToSlash(filepath.Clean(relPath))
	kind, err := runGit(ctx, dir, nil, 64, "cat-file", "-t", object)
	if err != nil {
		return nil, false, nil
	}
	if strings.TrimSpace(string(kind)) != "blob" {
		return nil, false, errors.New("git entry is not a regular file")
	}
	sizeOut, err := runGit(ctx, dir, nil, 64, "cat-file", "-s", object)
	if err != nil {
		return nil, false, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
	if err != nil {
		return nil, false, err
	}
	if size > maxBytes {
		return nil, true, ErrTooLarge
	}
	data, err := runGit(ctx, dir, nil, maxBytes+1, "cat-file", "blob", object)
	return data, err == nil, err
}

// ResolveSourceRefs returns (baseRef, targetRef, baselineLabel) for non-uncommitted diff sources.
// Empty targetRef means compare baseRef against the live working tree.
func ResolveSourceRefs(ctx context.Context, dir, source, taskID, commitSHA string) (string, string, string, error) {
	switch source {
	case "turn":
		if !safeTaskID.MatchString(taskID) {
			return "", "", "", ErrBadRef
		}
		beforeOID, ok := ResolveRef(ctx, dir, RefPrefix+taskID+"/before^{tree}")
		if !ok {
			return "", "", "", errors.New("turn snapshot unavailable for this task")
		}
		afterOID, okAfter := ResolveRef(ctx, dir, RefPrefix+taskID+"/after^{tree}")
		if okAfter {
			return beforeOID, afterOID, "turn_snapshot", nil
		}
		return beforeOID, "", "turn_snapshot_live", nil
	case "branch":
		base := DefaultBaseBranch(ctx, dir)
		if base == "" {
			return "", "", "", errors.New("base branch not found")
		}
		mb, err := runGit(ctx, dir, nil, 256, "merge-base", "HEAD", base)
		if err != nil {
			return "", "", "", err
		}
		mbOID := strings.TrimSpace(string(mb))
		if !safeCommit.MatchString(mbOID) {
			return "", "", "", ErrBadRef
		}
		return mbOID, "HEAD", "branch:" + base, nil
	case "commit":
		if !safeCommit.MatchString(commitSHA) {
			return "", "", "", ErrBadRef
		}
		if _, ok := ResolveRef(ctx, dir, commitSHA+"^{commit}"); !ok {
			return "", "", "", ErrBadRef
		}
		parentOID, hasParent := ResolveRef(ctx, dir, commitSHA+"^^{tree}")
		if !hasParent {
			// Initial commit: empty tree OID
			return "4b825dc642cb6eb9a060e54bf8d69288fbee4904", commitSHA, "commit:" + commitSHA[:min(7, len(commitSHA))], nil
		}
		return parentOID, commitSHA, "commit:" + commitSHA[:min(7, len(commitSHA))], nil
	default:
		return "", "", "", fmt.Errorf("unsupported diff source %q", source)
	}
}
