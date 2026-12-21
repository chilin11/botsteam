package worktree

import (
	"botsteam/internal/gitref"
	"botsteam/internal/process"
	"botsteam/internal/safefile"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const configRelPath = ".botsteam/worktree.json"
const approvalFile = ".approved-script"

// Approvals are separate atomic records, never a shared read/modify/write map.
func (m *Manager) script(project, repo string, main gitref.RestoreState) (ScriptSpec, string, bool) {
	root, err := os.OpenRoot(repo)
	if err != nil {
		return ScriptSpec{}, "", false
	}
	defer root.Close()
	raw, err := readRegular(root, configRelPath, 32<<10)
	var spec ScriptSpec
	if err != nil || json.Unmarshal(raw, &spec) != nil {
		return ScriptSpec{}, "", false
	}
	spec.Setup = strings.TrimSpace(spec.Setup)
	spec.Cleanup = strings.TrimSpace(spec.Cleanup)
	if spec.Setup == "" && spec.Cleanup == "" {
		return ScriptSpec{}, "", false
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(project+"\x00"+main.Identity+"\x00"+main.Head+"\x00"+string(raw))))
	dir, err := m.projectDir(project, false)
	if err != nil {
		return spec, digest, false
	}
	approvals, err := os.OpenRoot(dir)
	if err != nil {
		return spec, digest, false
	}
	defer approvals.Close()
	data, err := readRegular(approvals, approvalFile, 64)
	return spec, digest, err == nil && string(data) == digest
}
func (m *Manager) describeScripts(info *Info, repo string, main gitref.RestoreState) {
	spec, digest, approved := m.script(info.ProjectID, repo, main)
	info.ScriptSHA = digest
	info.ScriptApproved = approved
	info.RequiresScriptApproval = digest != "" && !approved
	info.ScriptSetup = spec.Setup
	info.ScriptCleanup = spec.Cleanup
}
func (m *Manager) InspectScripts(projectID, repoRoot string) (ScriptSpec, string, bool) {
	repo, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return ScriptSpec{}, "", false
	}
	main, _, err := checkout(context.Background(), repo)
	if err != nil {
		return ScriptSpec{}, "", false
	}
	return m.script(projectID, repo, main)
}
func (m *Manager) ApproveScripts(projectID, repoRoot, expectedSHA string) (bool, error) {
	if !safeScope.MatchString(projectID) || expectedSHA == "" {
		return false, ErrBadName
	}
	_, digest, _ := m.InspectScripts(projectID, repoRoot)
	if digest == "" || digest != expectedSHA {
		return false, errors.New("script digest changed or missing; reload before approving")
	}
	dir, err := m.projectDir(projectID, true)
	if err != nil {
		return false, err
	}
	err = safefile.WritePrivate(filepath.Join(dir, approvalFile), []byte(digest))
	return err == nil, err
}

type setupOutput struct {
	strings.Builder
	truncated bool
}

func (b *setupOutput) Write(p []byte) (int, error) {
	n := len(p)
	if left := 16384 - b.Len(); n > left {
		b.truncated = true
		p = p[:left]
	}
	_, _ = b.Builder.Write(p)
	return n, nil
}
func (m *Manager) RunApprovedSetup(ctx context.Context, projectID, repoRoot, scope string) (string, error) {
	return m.RunApprovedSetupSHA(ctx, projectID, repoRoot, scope, "")
}
func (m *Manager) RunApprovedSetupSHA(ctx context.Context, projectID, repoRoot, scope, expected string) (string, error) {
	repo, path, st, err := m.verified(ctx, projectID, repoRoot, scope)
	if err != nil {
		return "", err
	}
	main, _, err := checkout(ctx, repo)
	if err != nil {
		return "", err
	}
	spec, digest, approved := m.script(projectID, repo, main)
	if digest == "" || spec.Setup == "" {
		return "", errors.New("no setup script configured for this repository")
	}
	if !approved || expected != "" && expected != digest || main.Head[:40] != st.Head[:40] {
		return "", errors.New("setup script requires explicit user approval before execution")
	}
	sh, err := setupShell()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	cmd := exec.Command(sh, "-c", spec.Setup)
	cmd.Dir = path
	var out setupOutput
	cmd.Stdout = &out
	cmd.Stderr = &out
	proc, err := process.Start(cmd)
	if err != nil {
		return "", err
	}
	select {
	case <-ctx.Done():
		proc.RequestStop()
	case <-proc.Done():
	}
	err = errors.Join(proc.Wait(), proc.CleanupError(), ctx.Err())
	if out.truncated {
		out.WriteString("\n… [bounded]")
	}
	return out.String(), err
}
