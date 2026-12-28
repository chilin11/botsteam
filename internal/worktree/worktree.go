// Package worktree provides opt-in per-thread Git Worktree isolation with
// .worktreeinclude ignored-file sync, warm checkout cache metadata, and an
// explicit user approval gate for any repository-declared setup/cleanup scripts.
package worktree

import (
	"botsteam/internal/gitref"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	safeScope  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	ErrNotGit  = errors.New("project root is not a Git repository")
	ErrBadName = errors.New("invalid worktree scope")
)

type ScriptSpec struct {
	Setup   string `json:"setup,omitempty"`
	Cleanup string `json:"cleanup,omitempty"`
}

type Info struct {
	CanonicalRoot, RepositoryRoot, RepositoryIdentity, WorktreeIdentity, CommonDir string           `json:"-"`
	BaseCommit, BaseTree, BaseBranch                                               string           `json:"-"`
	SkippedIncludes                                                                []SkippedInclude `json:"skipped_includes,omitempty"`
	DiskOverride                                                                   *DiskWarning     `json:"-"`
	ProjectID                                                                      string           `json:"project_id"`
	Scope                                                                          string           `json:"scope"`
	Path                                                                           string           `json:"path"`
	HeadSHA                                                                        string           `json:"head_sha,omitempty"`
	CreatedAt                                                                      string           `json:"created_at,omitempty"`
	CopiedIncludes                                                                 []string         `json:"copied_includes,omitempty"`
	RequiresScriptApproval                                                         bool             `json:"requires_script_approval"`
	ScriptSHA                                                                      string           `json:"script_sha,omitempty"`
	ScriptSetup                                                                    string           `json:"script_setup,omitempty"`
	ScriptCleanup                                                                  string           `json:"script_cleanup,omitempty"`
	ScriptApproved                                                                 bool             `json:"script_approved"`
}

type Manager struct {
	baseDir   string
	available func(string) (int64, error)
}

func NewManager(dataDir string) *Manager {
	return &Manager{baseDir: filepath.Join(dataDir, "worktrees"), available: diskAvailable}
}

type Options struct {
	BaseCommit         string
	RepositoryIdentity string
	CreateOnly         bool
	AllowLowDiskSpace  bool
}

func (m *Manager) Ensure(ctx context.Context, projectID, repoRoot, scope string) (*Info, error) {
	return m.EnsureWithOptions(ctx, projectID, repoRoot, scope, Options{})
}

// PlanCreate returns the immutable identity for the SQLite intent before any
// checkout. Capacity warnings retain the plan for a user-confirmed retry.
func (m *Manager) PlanCreate(ctx context.Context, projectID, repoRoot, scope string) (*Info, error) {
	return m.ensure(ctx, projectID, repoRoot, scope, Options{CreateOnly: true}, true)
}

func (m *Manager) EnsureWithOptions(ctx context.Context, projectID, repoRoot, scope string, opts Options) (*Info, error) {
	return m.ensure(ctx, projectID, repoRoot, scope, opts, false)
}

func (m *Manager) ensure(ctx context.Context, projectID, repoRoot, scope string, opts Options, planOnly bool) (*Info, error) {
	if !safeScope.MatchString(scope) || !filepath.IsLocal(scope) || !safeScope.MatchString(projectID) {
		return nil, ErrBadName
	}
	repo, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil, err
	}
	main, dir, err := checkout(ctx, repo)
	if err != nil {
		return nil, err
	}
	if opts.RepositoryIdentity != "" && opts.RepositoryIdentity != main.Identity {
		return nil, ErrIdentity
	}
	parent, err := m.projectDir(projectID, true)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(parent, scope)
	info := &Info{ProjectID: projectID, Scope: scope, Path: filepath.Join(m.baseDir, projectID, scope), CanonicalRoot: path, RepositoryRoot: repo, RepositoryIdentity: main.Identity, CommonDir: main.CommonDir}
	if _, err = os.Lstat(path); os.IsNotExist(err) {
		if head, _, err := registered(ctx, repo, path); err != nil {
			return nil, err
		} else if head != "" {
			return nil, ErrIdentity
		}
		commit, ref, _ := strings.Cut(main.Head, ":")
		if opts.BaseCommit != "" && opts.BaseCommit != commit {
			return nil, ErrIdentity
		}
		if err = safeConfig(ctx, repo, dir); err != nil {
			return nil, err
		}
		if err = clean(ctx, repo, false); err != nil {
			return nil, err
		}
		tree, err := runGit(ctx, repo, "rev-parse", "--verify", commit+"^{tree}")
		if err != nil {
			return nil, err
		}
		info.BaseCommit = commit
		info.BaseTree = strings.TrimSpace(string(tree))
		if !main.Detached {
			info.BaseBranch = strings.TrimPrefix(ref, "ref: refs/heads/")
		}
		estimate, err := estimateCheckout(ctx, repo, commit)
		if err != nil {
			return nil, err
		}
		plan, err := planIncludes(ctx, repo)
		if err != nil {
			return nil, err
		}
		if warning := m.checkDisk(parent, main.CommonDir, estimate, plan.size); warning != nil {
			if !opts.AllowLowDiskSpace || opts.RepositoryIdentity != main.Identity || opts.BaseCommit != commit {
				if planOnly {
					return info, warning
				}
				return nil, warning
			}
			info.DiskOverride = warning
		}
		if planOnly {
			return info, nil
		}
		current, currentDir, err := checkout(ctx, repo)
		if err != nil {
			return nil, err
		}
		if current.Identity != main.Identity || current.Head != main.Head {
			return nil, ErrIdentity
		}
		if err = safeConfig(ctx, repo, currentDir); err != nil {
			return nil, err
		}
		if err = clean(ctx, repo, false); err != nil {
			return nil, err
		}
		if real, err := filepath.EvalSymlinks(parent); err != nil || !gitref.SamePath(real, parent) {
			return nil, ErrIdentity
		}
		// Reserve the leaf exclusively. Git accepts an empty directory but must
		// never adopt an existing one, even when two Managers create concurrently.
		parentRoot, err := os.OpenRoot(parent)
		if err != nil {
			return nil, err
		}
		defer parentRoot.Close()
		if err = parentRoot.Mkdir(scope, 0700); err != nil {
			return nil, err
		}
		leaf, err := parentRoot.Lstat(scope)
		if err != nil || !leaf.IsDir() {
			return nil, ErrIdentity
		}
		if real, err := filepath.EvalSymlinks(path); err != nil || !gitref.SamePath(real, path) {
			return nil, ErrIdentity
		}
		if _, err = runGit(ctx, repo, "worktree", "add", "--detach", path, commit); err != nil {
			return nil, err
		}
		st, err := inspect(ctx, repo, path, main)
		if err != nil {
			return nil, err
		}
		if now, err := os.Lstat(path); err != nil || !os.SameFile(leaf, now) || st.Head[:40] != commit {
			return nil, ErrIdentity
		}
		info.WorktreeIdentity = st.Identity
		info.CopiedIncludes, err = plan.copy(ctx, repo, path)
		if err != nil {
			return nil, err
		}
		info.SkippedIncludes = plan.skipped
		info.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	} else if err != nil {
		return nil, err
	} else if opts.CreateOnly {
		return nil, ErrExists
	}
	st, err := inspect(ctx, repo, path, main)
	if err != nil {
		return nil, err
	}
	if info.WorktreeIdentity != "" && (info.WorktreeIdentity != st.Identity || info.BaseCommit != st.Head[:40]) {
		return nil, ErrIdentity
	}
	info.WorktreeIdentity = st.Identity
	info.HeadSHA = st.Head[:40]
	m.describeScripts(info, repo, main)
	return info, nil
}

func (m *Manager) List(projectID, repoRoot string) ([]Info, error) {
	dir, err := m.projectDir(projectID, false)
	if os.IsNotExist(err) {
		return []Info{}, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	repo, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	main, _, err := checkout(ctx, repo)
	if err != nil {
		return nil, err
	}
	result := make([]Info, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !safeScope.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		st, err := inspect(ctx, repo, path, main)
		if err != nil {
			if errors.Is(err, ErrIdentity) || errors.Is(err, ErrNotGit) {
				continue
			}
			return nil, err
		}
		info := Info{ProjectID: projectID, Scope: e.Name(), Path: filepath.Join(m.baseDir, projectID, filepath.Base(path)), CanonicalRoot: path, HeadSHA: st.Head[:40], RepositoryIdentity: main.Identity, WorktreeIdentity: st.Identity, CommonDir: st.CommonDir}
		m.describeScripts(&info, repo, main)
		result = append(result, info)
	}
	return result, nil
}

func (m *Manager) verified(ctx context.Context, projectID, repoRoot, scope string) (string, string, gitref.RestoreState, error) {
	var zero gitref.RestoreState
	if !safeScope.MatchString(scope) || !filepath.IsLocal(scope) {
		return "", "", zero, ErrBadName
	}
	parent, err := m.projectDir(projectID, false)
	if err != nil {
		return "", "", zero, err
	}
	repo, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return "", "", zero, err
	}
	main, _, err := checkout(ctx, repo)
	if err != nil {
		return "", "", zero, err
	}
	path := filepath.Join(parent, scope)
	st, err := inspect(ctx, repo, path, main)
	return repo, path, st, err
}

// Verify never creates a missing checkout. Reconciliation must compare the
// returned identities against the frozen binding, not merely a scope name.
func (m *Manager) Verify(ctx context.Context, projectID, repoRoot, scope string) (*Info, error) {
	repo, path, st, err := m.verified(ctx, projectID, repoRoot, scope)
	if err != nil {
		return nil, err
	}
	main, _, err := checkout(ctx, repo)
	if err != nil {
		return nil, err
	}
	if !gitref.SamePath(main.CommonDir, st.CommonDir) {
		return nil, ErrIdentity
	}
	return &Info{ProjectID: projectID, Scope: scope, Path: filepath.Join(m.baseDir, projectID, scope), CanonicalRoot: path, RepositoryRoot: repo, RepositoryIdentity: main.Identity, WorktreeIdentity: st.Identity, CommonDir: st.CommonDir, HeadSHA: st.Head[:40]}, nil
}

func (m *Manager) Remove(ctx context.Context, projectID, repoRoot, scope string) error {
	info, err := m.Verify(ctx, projectID, repoRoot, scope)
	if err != nil {
		return err
	}
	repo, path := info.RepositoryRoot, info.CanonicalRoot
	current, dir, err := checkout(ctx, path)
	if err != nil {
		return err
	}
	if current.Identity != info.WorktreeIdentity {
		return ErrIdentity
	}
	if err = safeConfig(ctx, path, dir); err != nil {
		return err
	}
	if err = removalSafety(ctx, path); err != nil {
		return err
	}
	if err = clean(ctx, path, true); err != nil {
		return err
	}
	if err = checkPaused(dir); err != nil {
		return err
	}
	if _, err = runGit(ctx, repo, "worktree", "remove", path); err != nil {
		return err
	}
	return m.ConfirmAbsent(ctx, projectID, repo, scope, info.RepositoryIdentity, path)
}
