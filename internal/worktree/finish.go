package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"botsteam/internal/core"
)

type FinishPlan struct {
	StagedTree     string   `json:"staged_tree"`
	ExcludedPaths  []string `json:"excluded_paths"`
	Action         string   `json:"action"`
	Branch         string   `json:"branch_name,omitempty"`
	Base           string   `json:"base_commit"`
	Head           string   `json:"workspace_head"`
	Tree           string   `json:"workspace_tree"`
	Index          string   `json:"workspace_index"`
	Files          string   `json:"files_digest"`
	TargetBranch   string   `json:"target_branch"`
	TargetHead     string   `json:"target_head"`
	TargetIndex    string   `json:"target_index"`
	Candidate      string   `json:"candidate"`
	Result         string   `json:"result_commit"`
	Changed        int      `json:"changed_files"`
	Unmerged       int      `json:"unmerged_files"`
	Untracked      int      `json:"untracked_files"`
	Ignored        int      `json:"ignored_files"`
	IgnoredPaths   []string `json:"ignored_paths"`
	UntrackedPaths []string `json:"untracked_paths"`
	Conflicts      []string `json:"conflicts"`
	Stamp          int64    `json:"stamp"`
	WorkspaceRev   int64    `json:"workspace_revision"`
}

func (p FinishPlan) Digest() string { raw, _ := json.Marshal(p); return digest(raw) }
func validateBranch(ctx context.Context, repo, name string) error {
	lower := strings.ToLower(name)
	if name == "" || name == "@" || strings.HasPrefix(lower, "remotes/") || strings.HasPrefix(lower, "tags/") || strings.HasPrefix(lower, "heads/") || strings.HasPrefix(lower, "botsteam-") || len(name) > 200 || strings.HasPrefix(name, "-") || strings.Contains(name, "@{") || strings.HasPrefix(lower, "refs/") || strings.HasPrefix(lower, "botsteam/") || lower == "head" || lower == "botsteam" || strings.ContainsAny(name, "\x00\r\n") {
		return ErrBranch
	}
	got, err := gitLine(ctx, repo, "check-ref-format", "--branch", name)
	if err != nil || got != name {
		return ErrBranch
	}
	ref := "refs/heads/" + name
	if _, err := runGit(ctx, repo, "show-ref", "--verify", "--quiet", ref); err == nil {
		return ErrBranchExists
	} else {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return ErrState
		}
	}
	return nil
}
func mergeCandidate(ctx context.Context, repo string, p *FinishPlan) error {
	if p.TargetBranch == "" {
		return ErrTargetBranch
	}
	if err := clean(ctx, repo, false); err != nil {
		return err
	}
	out, err := runGit(ctx, repo, "merge-tree", "--write-tree", "--name-only", "-z", p.TargetHead, p.Candidate)
	fields := bytes.Split(out, []byte{0})
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(fields) < 2 {
			return ErrState
		}
		for _, path := range fields[1:] {
			if len(path) == 0 || len(p.Conflicts) >= 128 {
				break
			}
			if filepath.IsLocal(string(path)) {
				p.Conflicts = append(p.Conflicts, string(path))
			}
		}
		return ErrConflict
	}
	merged := string(fields[0])
	if len(merged) != 40 {
		return ErrState
	}
	if _, err = estimateCheckout(ctx, repo, merged); err != nil {
		return err
	}
	changed, err := changedNames(ctx, repo, p.TargetHead, merged)
	if err != nil {
		return err
	}
	if err = safeAttributes(ctx, repo, changed); err != nil {
		return err
	}
	ignored, err := listOther(ctx, repo, true)
	if err != nil {
		return err
	}
	ignoredFiles, ignoredParents := map[string]bool{}, map[string]bool{}
	for _, name := range ignored {
		key := strings.ToLower(name)
		ignoredFiles[key] = true
		for parent := filepath.Dir(key); parent != "."; parent = filepath.Dir(parent) {
			ignoredParents[filepath.ToSlash(parent)] = true
		}
	}
	for _, name := range changed {
		key := strings.ToLower(name)
		if ignoredParents[key] {
			return ErrDirty
		}
		for part := key; part != "."; part = filepath.Dir(part) {
			if ignoredFiles[filepath.ToSlash(part)] {
				return ErrDirty
			}
		}
	}
	if p.TargetHead == p.Candidate {
		p.Result = p.TargetHead
		return nil
	}
	if merged == p.Tree && p.TargetHead == p.Base {
		p.Result = p.Candidate
		return nil
	}
	p.Result, err = commitTree(ctx, repo, merged, p.Stamp, p.TargetHead, p.Candidate)
	return err
}
func (m *Manager) PlanFinish(ctx context.Context, b core.ExecutionBinding, action, branch string, stamp int64) (FinishPlan, error) {
	p := FinishPlan{Action: action, Branch: branch, Stamp: stamp, Base: b.BaseCommit, WorkspaceRev: b.WorkspaceRev, Conflicts: []string{}}
	if stamp == 0 {
		p.Stamp = time.Now().Unix()
	}
	if action != "branch" && branch != "" || action != "merge" && action != "discard" && action != "branch" {
		return p, ErrBranch
	}
	repo, root := b.RepositoryRoot, b.CanonicalRoot
	info, err := m.Verify(ctx, b.ProjectID, repo, b.Scope)
	if err != nil || info.WorktreeIdentity != b.WorktreeIdentity || info.CanonicalRoot != root || info.RepositoryIdentity != b.RepositoryIdentity || info.CommonDir != b.CommonDir {
		return p, ErrIdentity
	}
	main, dir, err := checkout(ctx, repo)
	if err != nil || main.Identity != b.RepositoryIdentity {
		return p, ErrIdentity
	}
	p.TargetHead = main.Head[:40]
	if !main.Detached {
		p.TargetBranch = strings.TrimPrefix(main.Head[41:], "ref: refs/heads/")
	}
	if err = safeConfig(ctx, repo, dir); err != nil {
		return p, err
	}
	if action == "branch" {
		if err = validateBranch(ctx, repo, branch); err != nil {
			return p, err
		}
	}
	if action == "merge" {
		if err = clean(ctx, repo, false); err != nil {
			return p, err
		}
	}
	p.TargetIndex, err = indexWitness(ctx, repo)
	if err != nil {
		return p, err
	}
	st, dir, err := checkout(ctx, root)
	if err != nil || st.Identity != b.WorktreeIdentity || !st.Detached {
		return p, ErrIdentity
	}
	if err = safeConfig(ctx, root, dir); err != nil {
		return p, err
	}
	if err = removalSafety(ctx, root); err != nil {
		return p, err
	}
	p.Head = st.Head[:40]
	if _, err = runGit(ctx, root, "merge-base", "--is-ancestor", p.Base, p.Head); err != nil {
		return p, ErrState
	}
	baseTree, err := gitLine(ctx, root, "rev-parse", "--verify", p.Base+"^{tree}")
	if err != nil || baseTree != b.BaseTree {
		return p, ErrIdentity
	}
	p.Index, err = indexWitness(ctx, root)
	if err != nil {
		return p, err
	}
	var paths []string
	p.Files, paths, err = manifest(ctx, root)
	if err != nil {
		return p, err
	}
	p.IgnoredPaths, err = listOther(ctx, root, true)
	if err != nil {
		return p, err
	}
	p.Ignored = len(p.IgnoredPaths)
	p.UntrackedPaths, err = listOther(ctx, root, false)
	if err != nil {
		return p, err
	}
	p.Untracked = len(p.UntrackedPaths)
	if err = safeAttributes(ctx, root, paths); err != nil {
		return p, err
	}
	p.Tree, err = candidate(ctx, root, paths, p.IgnoredPaths, &p)
	if err != nil {
		return p, err
	}
	after, _, err := manifest(ctx, root)
	if err != nil || after != p.Files {
		return p, ErrStale
	}
	changed, err := changedNames(ctx, root, p.Base, p.Tree)
	if err != nil {
		return p, err
	}
	p.Changed = len(changed)
	different, err := changedNames(ctx, root, p.TargetHead, p.Tree)
	if err != nil {
		return p, err
	}
	set := map[string]bool{}
	for _, name := range different {
		set[name] = true
	}
	for _, name := range changed {
		if set[name] {
			p.Unmerged++
		}
	}
	headTree, err := gitLine(ctx, root, "rev-parse", "--verify", p.Head+"^{tree}")
	if err != nil {
		return p, err
	}
	if p.StagedTree != p.Tree && p.StagedTree != headTree {
		// A second edit can replace an already staged version. Never delete
		// that version as an incidental consequence of delivering live files.
		staged, err := changedNames(ctx, root, headTree, p.StagedTree)
		if err != nil {
			return p, err
		}
		unstaged, err := changedNames(ctx, root, p.StagedTree, p.Tree)
		if err != nil {
			return p, err
		}
		overlap := map[string]bool{}
		for _, name := range staged {
			overlap[name] = true
		}
		for _, name := range unstaged {
			if overlap[name] {
				p.ExcludedPaths = append(p.ExcludedPaths, name)
			}
		}
	}
	p.Candidate = p.Head
	if headTree != p.Tree {
		p.Candidate, err = commitTree(ctx, root, p.Tree, p.Stamp, p.Head)
		if err != nil {
			return p, err
		}
	}
	if p.Candidate == p.Head && p.Unmerged > 0 {
		if _, err := runGit(ctx, repo, "merge-base", "--is-ancestor", p.Candidate, p.TargetHead); err == nil {
			p.Unmerged = 0
		}
	}
	switch action {
	case "merge":
		err = mergeCandidate(ctx, repo, &p)
	case "branch":
		p.Result = p.Candidate
	}
	return p, err
}
func (m *Manager) ValidateFinish(ctx context.Context, b core.ExecutionBinding, old FinishPlan) error {
	main, _, err := checkout(ctx, b.RepositoryRoot)
	if err != nil || main.Identity != b.RepositoryIdentity {
		return ErrIdentity
	}
	branch := ""
	if !main.Detached {
		branch = strings.TrimPrefix(main.Head[41:], "ref: refs/heads/")
	}
	if branch != old.TargetBranch {
		return ErrTargetBranch
	}
	if main.Head[:40] != old.TargetHead {
		return ErrTargetHead
	}
	current, err := m.PlanFinish(ctx, b, old.Action, old.Branch, old.Stamp)
	if err != nil {
		return err
	}
	if current.Digest() != old.Digest() {
		return ErrStale
	}
	return nil
}
func checkSource(ctx context.Context, m *Manager, b core.ExecutionBinding, p FinishPlan) error {
	info, err := m.Verify(ctx, b.ProjectID, b.RepositoryRoot, b.Scope)
	if err != nil || info.WorktreeIdentity != b.WorktreeIdentity || info.RepositoryIdentity != b.RepositoryIdentity || info.CanonicalRoot != b.CanonicalRoot || info.HeadSHA != p.Head {
		return ErrIdentity
	}
	_, dir, err := checkout(ctx, b.CanonicalRoot)
	if err != nil {
		return err
	}
	if err = checkPaused(dir); err != nil {
		return err
	}
	if err = removalSafety(ctx, b.CanonicalRoot); err != nil {
		return err
	}
	index, err := indexWitness(ctx, b.CanonicalRoot)
	if err != nil {
		return err
	}
	if index != p.Index {
		return ErrStale
	}
	files, _, err := manifest(ctx, b.CanonicalRoot)
	if err != nil || files != p.Files {
		return ErrStale
	}
	return nil
}
func (m *Manager) Publish(ctx context.Context, b core.ExecutionBinding, p FinishPlan, id string) error {
	if !safeScope.MatchString(id) || !safeScope.MatchString(b.ID) {
		return ErrIdentity
	}
	if err := checkSource(ctx, m, b, p); err != nil {
		return err
	}
	repo := b.RepositoryRoot
	pin := fmt.Sprintf("refs/botsteam/workspaces/%s/%d/%s", b.ID, b.Generation, id)
	oid := p.Result
	if p.Action == "discard" {
		oid = p.Candidate
	}
	if len(p.ExcludedPaths) > 0 {
		if _, err := runGit(ctx, repo, "update-ref", "--no-deref", pin+"-staged", p.StagedTree, strings.Repeat("0", 40)); err != nil {
			return err
		}
	}
	if _, err := runGit(ctx, repo, "update-ref", "--no-deref", pin, oid, strings.Repeat("0", 40)); err != nil {
		return err
	}
	switch p.Action {
	case "branch":
		if err := validateBranch(ctx, repo, p.Branch); err != nil {
			return err
		}
		if _, err := runGit(ctx, repo, "update-ref", "--no-deref", "refs/heads/"+p.Branch, p.Result, strings.Repeat("0", 40)); err != nil {
			return err
		}
	case "merge":
		if err := m.ValidateFinish(ctx, b, p); err != nil {
			return err
		}
		if _, err := runGit(ctx, repo, "merge-base", "--is-ancestor", p.TargetHead, p.Result); err != nil {
			return err
		}
		// A failed ref CAS after read-tree is uncertain. Never reset or
		// overwrite a different branch when an external checkout wins.
		if _, err := runGit(ctx, repo, "read-tree", "-u", "-m", p.TargetHead, p.Result); err != nil {
			return err
		}
		current, _, err := checkout(ctx, repo)
		if err != nil || current.Identity != b.RepositoryIdentity || current.Head != p.TargetHead+":ref: refs/heads/"+p.TargetBranch {
			return ErrTargetBranch
		}
		if _, err = runGit(ctx, repo, "update-ref", "--no-deref", "refs/heads/"+p.TargetBranch, p.Result, p.TargetHead); err != nil {
			return err
		}
	case "discard":
		return nil
	default:
		return ErrState
	}
	return VerifyDelivery(ctx, b, p)
}
func VerifyDelivery(ctx context.Context, b core.ExecutionBinding, p FinishPlan) error {
	repo := b.RepositoryRoot
	main, dir, err := checkout(ctx, repo)
	if err != nil || main.Identity != b.RepositoryIdentity {
		return ErrIdentity
	}
	if p.Action == "branch" {
		head, err := gitLine(ctx, repo, "rev-parse", "--verify", "refs/heads/"+p.Branch)
		if err != nil || head != p.Result {
			return ErrState
		}
		return nil
	}
	if p.Action != "merge" || main.Head != p.Result+":ref: refs/heads/"+p.TargetBranch {
		return ErrState
	}
	if err = safeConfig(ctx, repo, dir); err != nil {
		return err
	}
	return clean(ctx, repo, false)
}
func (m *Manager) RemoveConfirmed(ctx context.Context, b core.ExecutionBinding, p FinishPlan) error {
	if p.Action != "discard" {
		if p.Ignored != 0 || len(p.ExcludedPaths) > 0 {
			return ErrState
		}
		if err := VerifyDelivery(ctx, b, p); err != nil {
			return err
		}
	}
	if err := checkSource(ctx, m, b, p); err != nil {
		return err
	}
	_, dir, err := checkout(ctx, b.CanonicalRoot)
	if err != nil {
		return err
	}
	if err = safeConfig(ctx, b.CanonicalRoot, dir); err != nil {
		return err
	}
	if _, err = os.Lstat(filepath.Join(dir, "locked")); !os.IsNotExist(err) {
		return ErrState
	}
	if _, err = runGit(ctx, b.RepositoryRoot, "worktree", "remove", "--force", b.CanonicalRoot); err != nil {
		return err
	}
	return m.ConfirmAbsent(ctx, b.ProjectID, b.RepositoryRoot, b.Scope, b.RepositoryIdentity, b.CanonicalRoot)
}

func CheckBaseline(ctx context.Context, repo string) error {
	real, err := filepath.EvalSymlinks(repo)
	if err != nil || !filepath.IsAbs(real) {
		return ErrNotGit
	}
	top, err := gitLine(ctx, real, "rev-parse", "--show-toplevel")
	if err != nil {
		return ErrNotGit
	}
	if top != real {
		return errors.New("repository_root_required")
	}
	if _, err = runGit(ctx, real, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return errors.New("missing_base_commit")
	}
	_, dir, err := checkout(ctx, real)
	if err != nil {
		return err
	}
	if err = safeConfig(ctx, real, dir); err != nil {
		return err
	}
	return clean(ctx, real, false)
}

// Status is read-only: unlike finish-preview it must not stage even temporary
// copies of untracked user data into the shared Git object database.
func WorkspaceCounts(ctx context.Context, b core.ExecutionBinding) (FinishPlan, error) {
	var p FinishPlan
	main, _, err := checkout(ctx, b.RepositoryRoot)
	if err != nil || main.Identity != b.RepositoryIdentity {
		return p, ErrIdentity
	}
	st, dir, err := checkout(ctx, b.CanonicalRoot)
	if err != nil || st.Identity != b.WorktreeIdentity {
		return p, ErrIdentity
	}
	if err = safeConfig(ctx, b.CanonicalRoot, dir); err != nil {
		return p, err
	}
	if _, err = indexWitness(ctx, b.CanonicalRoot); err != nil {
		return p, err
	}
	others, err := listOther(ctx, b.CanonicalRoot, false)
	if err != nil {
		return p, err
	}
	ignored, err := listOther(ctx, b.CanonicalRoot, true)
	if err != nil {
		return p, err
	}
	p.Ignored = len(ignored)
	p.Untracked = len(others)
	changed := func(from string) (map[string]bool, error) {
		list, err := names(ctx, b.CanonicalRoot, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", from, "--")
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for _, name := range list {
			set[name] = true
		}
		if len(others) > 0 {
			tracked, err := names(ctx, b.CanonicalRoot, "ls-tree", "-r", "--name-only", "-z", from)
			if err != nil {
				return nil, err
			}
			inTree := map[string]bool{}
			for _, name := range tracked {
				inTree[name] = true
			}
			for _, name := range others {
				if inTree[name] {
					return nil, ErrState
				}
				set[name] = true
			}
		}
		return set, nil
	}
	diff, err := changed(b.BaseCommit)
	if err != nil {
		return p, err
	}
	p.Changed = len(diff)
	target, err := changed(main.Head[:40])
	if err != nil {
		return p, err
	}
	for name := range diff {
		if target[name] {
			p.Unmerged++
		}
	}
	return p, nil
}

func VerifyFinishPin(ctx context.Context, b core.ExecutionBinding, p FinishPlan, id string) error {
	if !safeScope.MatchString(b.ID) || !safeScope.MatchString(id) {
		return ErrIdentity
	}
	pin := fmt.Sprintf("refs/botsteam/workspaces/%s/%d/%s", b.ID, b.Generation, id)
	want := p.Result
	if p.Action == "discard" {
		want = p.Candidate
	}
	oid, err := gitLine(ctx, b.RepositoryRoot, "rev-parse", "--verify", pin)
	if err != nil || oid != want {
		return ErrState
	}
	return nil
}
