// Package worktree provides opt-in per-thread Git Worktree isolation with
// .worktreeinclude ignored-file sync, warm checkout cache metadata, and an
// explicit user approval gate for any repository-declared setup/cleanup scripts.
package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"botsteam/internal/gitref"
)

const (
	includeFileName   = ".worktreeinclude"
	configRelPath     = ".botsteam/worktree.json"
	approvalsFileName = "worktree-script-approvals.json"
	maxIncludeFiles   = 64
	maxIncludeBytes   = 2 << 20
	gitTimeout        = 15 * time.Second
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
	ProjectID              string   `json:"project_id"`
	Scope                  string   `json:"scope"`
	Path                   string   `json:"path"`
	HeadSHA                string   `json:"head_sha,omitempty"`
	CreatedAt              string   `json:"created_at,omitempty"`
	CopiedIncludes         []string `json:"copied_includes,omitempty"`
	RequiresScriptApproval bool     `json:"requires_script_approval"`
	ScriptSHA              string   `json:"script_sha,omitempty"`
	ScriptSetup            string   `json:"script_setup,omitempty"`
	ScriptCleanup          string   `json:"script_cleanup,omitempty"`
	ScriptApproved         bool     `json:"script_approved"`
}

type Manager struct {
	baseDir string
	mu      sync.Mutex
}

func NewManager(dataDir string) *Manager {
	return &Manager{baseDir: filepath.Join(dataDir, "worktrees")}
}

func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	tctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "--no-pager"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	}
	cmd.Env = gitref.HostGitEnvironment(cmd.Env)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg != "" {
				return out.Bytes(), fmt.Errorf("%w: %s", err, msg)
			}
			return out.Bytes(), err
		}
		return out.Bytes(), nil
	case <-tctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return nil, tctx.Err()
	}
}

func (m *Manager) approvalsPath() string {
	return filepath.Join(m.baseDir, approvalsFileName)
}

func (m *Manager) loadApprovalsLocked() map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(m.approvalsPath())
	if err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (m *Manager) saveApprovalsLocked(data map[string]string) error {
	if err := os.MkdirAll(m.baseDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(m.approvalsPath(), raw, 0o600)
}

// InspectScripts reads optional repository-declared worktree scripts and computes
// their deterministic SHA-256 digest without ever executing them.
func (m *Manager) InspectScripts(projectID, repoRoot string) (spec ScriptSpec, digest string, approved bool) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, configRelPath))
	if err != nil || len(raw) == 0 || len(raw) > 32*1024 {
		return ScriptSpec{}, "", false
	}
	if json.Unmarshal(raw, &spec) != nil {
		return ScriptSpec{}, "", false
	}
	spec.Setup = strings.TrimSpace(spec.Setup)
	spec.Cleanup = strings.TrimSpace(spec.Cleanup)
	if spec.Setup == "" && spec.Cleanup == "" {
		return ScriptSpec{}, "", false
	}
	sum := sha256.Sum256([]byte(spec.Setup + "\x00" + spec.Cleanup))
	digest = hex.EncodeToString(sum[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	approved = m.loadApprovalsLocked()[projectID] == digest
	return spec, digest, approved
}

// ApproveScripts records explicit user approval for the exact script SHA-256 digest.
func (m *Manager) ApproveScripts(projectID, repoRoot, expectedSHA string) (bool, error) {
	if projectID == "" || expectedSHA == "" {
		return false, ErrBadName
	}
	_, digest, _ := m.InspectScripts(projectID, repoRoot)
	if digest == "" || digest != expectedSHA {
		return false, errors.New("script digest changed or missing; reload before approving")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	approvals := m.loadApprovalsLocked()
	approvals[projectID] = digest
	return true, m.saveApprovalsLocked(approvals)
}

// Ensure creates or reuses an isolated detached Git worktree for (projectID, scope).
// It copies safe relative files listed in .worktreeinclude and reports whether
// repository-declared setup scripts still require explicit user approval.
func (m *Manager) Ensure(ctx context.Context, projectID, repoRoot, scope string) (*Info, error) {
	if !safeScope.MatchString(projectID) || !safeScope.MatchString(scope) {
		return nil, ErrBadName
	}
	if out, err := runGit(ctx, repoRoot, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(string(out)) != "true" {
		return nil, ErrNotGit
	}
	headRaw, err := runGit(ctx, repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	headSHA := strings.TrimSpace(string(headRaw))

	m.mu.Lock()
	wtPath := filepath.Join(m.baseDir, projectID, scope)
	if err := os.MkdirAll(filepath.Dir(wtPath), 0o700); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	_, statErr := os.Stat(filepath.Join(wtPath, ".git"))
	m.mu.Unlock()

	var copied []string
	if statErr != nil {
		if _, err := runGit(ctx, repoRoot, "worktree", "add", "--detach", wtPath, headSHA); err != nil {
			return nil, err
		}
		copied = copyWorktreeIncludes(repoRoot, wtPath)
	}
	spec, digest, approved := m.InspectScripts(projectID, repoRoot)
	return &Info{
		ProjectID:              projectID,
		Scope:                  scope,
		Path:                   wtPath,
		HeadSHA:                headSHA,
		CreatedAt:              time.Now().UTC().Format(time.RFC3339),
		CopiedIncludes:         copied,
		RequiresScriptApproval: digest != "" && !approved,
		ScriptSHA:              digest,
		ScriptSetup:            spec.Setup,
		ScriptCleanup:          spec.Cleanup,
		ScriptApproved:         approved,
	}, nil
}

// List returns managed isolated worktrees for projectID.
func (m *Manager) List(projectID, repoRoot string) ([]Info, error) {
	if !safeScope.MatchString(projectID) {
		return nil, ErrBadName
	}
	dir := filepath.Join(m.baseDir, projectID)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Info{}, nil
	}
	if err != nil {
		return nil, err
	}
	spec, digest, approved := m.InspectScripts(projectID, repoRoot)
	out := make([]Info, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || !safeScope.MatchString(entry.Name()) {
			continue
		}
		wtPath := filepath.Join(dir, entry.Name())
		if _, err := os.Stat(filepath.Join(wtPath, ".git")); err != nil {
			continue
		}
		out = append(out, Info{
			ProjectID:              projectID,
			Scope:                  entry.Name(),
			Path:                   wtPath,
			RequiresScriptApproval: digest != "" && !approved,
			ScriptSHA:              digest,
			ScriptSetup:            spec.Setup,
			ScriptCleanup:          spec.Cleanup,
			ScriptApproved:         approved,
		})
	}
	return out, nil
}

// Remove deletes a managed worktree cleanly via git worktree remove.
func (m *Manager) Remove(ctx context.Context, projectID, repoRoot, scope string) error {
	if !safeScope.MatchString(projectID) || !safeScope.MatchString(scope) {
		return ErrBadName
	}
	wtPath := filepath.Join(m.baseDir, projectID, scope)
	if _, err := os.Stat(wtPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if _, err := runGit(ctx, repoRoot, "worktree", "remove", "--force", wtPath); err != nil {
		_ = os.RemoveAll(wtPath)
		_, _ = runGit(ctx, repoRoot, "worktree", "prune")
	}
	return nil
}

// RunApprovedSetup executes the repository's setup script inside the managed
// worktree ONLY after verifying that its current SHA-256 digest matches an
// explicit user approval. Never runs unapproved or modified scripts.
func (m *Manager) RunApprovedSetup(ctx context.Context, projectID, repoRoot, scope string) (string, error) {
	if !safeScope.MatchString(projectID) || !safeScope.MatchString(scope) {
		return "", ErrBadName
	}
	spec, digest, approved := m.InspectScripts(projectID, repoRoot)
	if digest == "" || spec.Setup == "" {
		return "", errors.New("no setup script configured for this repository")
	}
	if !approved {
		return "", errors.New("setup script requires explicit user approval before execution")
	}
	wtPath := filepath.Join(m.baseDir, projectID, scope)
	if _, err := os.Stat(filepath.Join(wtPath, ".git")); err != nil {
		return "", errors.New("worktree does not exist")
	}
	tctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	sh, err := setupShell()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(sh, "-c", spec.Setup)
	cmd.Dir = wtPath
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		out := buf.String()
		if len(out) > 16384 {
			out = out[:16384] + "\n… [bounded]"
		}
		return out, err
	case <-tctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return "", tctx.Err()
	}
}

func withinRealDir(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// copyWorktreeIncludes copies safe relative regular files listed in .worktreeinclude
// (such as .env or .env.local) from repoRoot into wtPath, validating resolved real
// paths of every parent directory so symlinks cannot escape repoRoot or wtPath.
func copyWorktreeIncludes(repoRoot, wtPath string) []string {
	realRepo, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return nil
	}
	realWT, err := filepath.EvalSymlinks(wtPath)
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(realRepo, includeFileName))
	if err != nil {
		return nil
	}
	var copied []string
	for _, line := range strings.Split(string(raw), "\n") {
		if len(copied) >= maxIncludeFiles {
			break
		}
		rel := strings.TrimSpace(line)
		if rel == "" || strings.HasPrefix(rel, "#") || filepath.IsAbs(rel) {
			continue
		}
		clean := filepath.Clean(rel)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || strings.HasPrefix(clean, ".git") {
			continue
		}
		src := filepath.Join(realRepo, clean)
		st, err := os.Lstat(src)
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxIncludeBytes {
			continue
		}
		// Resolve parent directory and final path to block symlink-parent traversal.
		resolvedSrcParent, err := filepath.EvalSymlinks(filepath.Dir(src))
		if err != nil || !withinRealDir(realRepo, resolvedSrcParent) {
			continue
		}
		resolvedSrc, err := filepath.EvalSymlinks(src)
		if err != nil || !withinRealDir(realRepo, resolvedSrc) {
			continue
		}
		dst := filepath.Join(realWT, clean)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			continue
		}
		resolvedDstParent, err := filepath.EvalSymlinks(filepath.Dir(dst))
		if err != nil || !withinRealDir(realWT, resolvedDstParent) {
			continue
		}
		if dstSt, err := os.Lstat(dst); err == nil && dstSt.Mode()&os.ModeSymlink != 0 {
			continue
		}
		in, err := os.Open(resolvedSrc)
		if err != nil {
			continue
		}
		out, err := os.OpenFile(filepath.Join(resolvedDstParent, filepath.Base(clean)), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, st.Mode().Perm())
		if err != nil {
			in.Close()
			continue
		}
		_, copyErr := io.Copy(out, io.LimitReader(in, maxIncludeBytes+1))
		in.Close()
		closeErr := out.Close()
		if copyErr == nil && closeErr == nil {
			copied = append(copied, filepath.ToSlash(clean))
		}
	}
	return copied
}
