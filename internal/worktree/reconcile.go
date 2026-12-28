package worktree

import (
	"botsteam/internal/core"
	"context"
	"os"
	"path/filepath"
	"strings"
)

func (m *Manager) ConfirmAbsent(ctx context.Context, project, repo, scope, identity, root string) error {
	if !safeScope.MatchString(scope) {
		return ErrBadName
	}
	parent, err := m.projectDir(project, false)
	if err != nil {
		return err
	}
	if filepath.Join(parent, scope) != root {
		return ErrIdentity
	}
	original, err := os.Lstat(parent)
	if err != nil || !original.IsDir() {
		return ErrUnavailable
	}
	if _, err = os.Lstat(root); !os.IsNotExist(err) {
		return ErrIdentity
	}
	st, _, err := checkout(ctx, repo)
	if err != nil || st.Identity != identity {
		return ErrIdentity
	}
	head, _, err := registered(ctx, repo, root)
	if err != nil || head != "" {
		return ErrIdentity
	}
	// ENOENT also describes a disconnected ancestor. Recheck the exact
	// parent after Git has finished and require an independent directory read.
	if err = checkStorage(parent); err != nil {
		return err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return ErrUnavailable
	}
	for _, entry := range entries {
		if entry.Name() == scope {
			return ErrIdentity
		}
	}
	now, err := os.Lstat(parent)
	if err != nil || !os.SameFile(original, now) {
		return ErrUnavailable
	}
	if _, err = os.Lstat(root); !os.IsNotExist(err) {
		return ErrIdentity
	}
	return ctx.Err()
}

// Inventory only reports candidate names. It never follows or claims a leaf.
func (m *Manager) Inventory() (map[string][]string, error) {
	result := map[string][]string{}
	if err := checkStorage(m.baseDir); err != nil {
		return nil, err
	}
	if data, err := os.Lstat(filepath.Dir(m.baseDir)); err != nil || !data.IsDir() {
		return nil, ErrUnavailable
	}
	st, err := os.Lstat(m.baseDir)
	if os.IsNotExist(err) {
		return result, nil
	}
	if err != nil || !st.IsDir() {
		return nil, ErrIdentity
	}
	projects, err := os.ReadDir(m.baseDir)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if !p.IsDir() || !safeScope.MatchString(p.Name()) {
			continue
		}
		dir, err := m.projectDir(p.Name(), false)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, item := range entries {
			if !strings.HasPrefix(item.Name(), ".") && safeScope.MatchString(item.Name()) {
				result[p.Name()] = append(result[p.Name()], item.Name())
			}
		}
	}
	return result, nil
}

// Checkpointed only after checkout and include copying both completed. Neither
// the current main HEAD nor a lookalike .git file is evidence of completion.
func CreationWitness(ctx context.Context, root string) (string, error) {
	files, _, err := manifest(ctx, root)
	if err != nil {
		return "", err
	}
	index, err := indexWitness(ctx, root)
	if err != nil {
		return "", err
	}
	return digest([]byte(files + ":" + index)), nil
}

// Observe the pre-publication state without constructing a new candidate,
// updating refs or invoking git add. Only an exact source and target match
// can establish that an interrupted publication did not reach its destination.
func (m *Manager) FinishUnpublished(ctx context.Context, b core.ExecutionBinding, p FinishPlan) bool {
	if checkSource(ctx, m, b, p) != nil {
		return false
	}
	main, dir, err := checkout(ctx, b.RepositoryRoot)
	if err != nil || main.Identity != b.RepositoryIdentity || main.Head[:40] != p.TargetHead || safeConfig(ctx, b.RepositoryRoot, dir) != nil {
		return false
	}
	branch := ""
	if !main.Detached {
		branch = strings.TrimPrefix(main.Head[41:], "ref: refs/heads/")
	}
	if branch != p.TargetBranch {
		return false
	}
	idx, err := indexWitness(ctx, b.RepositoryRoot)
	if err != nil || idx != p.TargetIndex {
		return false
	}
	switch p.Action {
	case "branch":
		return validateBranch(ctx, b.RepositoryRoot, p.Branch) == nil
	case "merge":
		return p.Result != p.TargetHead && clean(ctx, b.RepositoryRoot, false) == nil
	case "discard":
		return true
	}
	return false
}
