package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
)

// A local project whose folder was deleted or moved keeps its conversation:
// the turn runs in a private empty CWD (like a directoryless chat), every
// workspace tool is refused by the host, and the model is told why. History
// stays bound to the original folder so it resumes once the folder returns.

type missingWorkspaceKey struct{}

// WithMissingWorkspace marks a Run whose project folder is unavailable.
func WithMissingWorkspace(ctx context.Context, path string) context.Context {
	if path == "" {
		return ctx
	}
	return context.WithValue(ctx, missingWorkspaceKey{}, path)
}

// MissingWorkspace returns the unavailable project folder for this Run, if any.
func MissingWorkspace(ctx context.Context) string {
	path, _ := ctx.Value(missingWorkspaceKey{}).(string)
	return path
}

func missingWorkspaceNote(path string) string {
	return "The project directory " + path + " no longer exists or is unavailable (deleted, moved or renamed). " +
		"This run uses a private empty temporary directory that is removed afterwards. File, shell, search, preview, Browser, MCP and plugin tools are refused in this run; do not retry them or delegate work that needs the folder. " +
		"Start your reply by telling the user that the working directory is missing, then help with what you can from the conversation. " +
		"To work on files again the user can restore the folder at that path, or choose another directory from the composer."
}

// sessionHeaderCwd reads the CWD recorded in a Pi session JSONL header.
func sessionHeaderCwd(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(f, 64*1024).ReadSlice('\n')
	if err != nil {
		return "", errors.New("invalid private Pi session header")
	}
	var header struct{ Type, Cwd string }
	if json.Unmarshal(line, &header) != nil || header.Type != "session" {
		return "", errors.New("invalid private Pi session identity")
	}
	return header.Cwd, nil
}

// restoreMissingSession rebinds this Run's session history (existing or newly
// created by Pi in the temporary CWD) back to the project folder. It must run
// after Pi has closed and before the chat lane/session is released.
func restoreMissingSession(dir, id, file, cwd string) error {
	if file == "" && dir != "" && id != "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), "_"+id+".jsonl") {
				file = filepath.Join(dir, entry.Name())
			}
		}
	}
	if file == "" || cwd == "" {
		return nil
	}
	if _, err := os.Lstat(file); err != nil {
		return nil // Pi never started a session; nothing to rebind
	}
	return rebaseDirectorylessSession(file, cwd)
}

// resolveLocalRunRoot resolves a local project's CWD. A deleted/moved project
// folder yields a private empty temporary CWD plus the missing folder path;
// directoryless chats keep failing closed on an unusable temporary root.
func resolveLocalRunRoot(p *core.Project, root string) (resolved, missing string, cleanup func(), err error) {
	cleanup = func() {}
	resolved, err = filepath.EvalSymlinks(root)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(resolved); err == nil && !info.IsDir() {
			err = errors.New("workspace is not a directory")
		}
	}
	if err == nil {
		return resolved, "", cleanup, nil
	}
	if core.IsDirectorylessProject(p) {
		return "", "", cleanup, fmt.Errorf("workspace: %w", err)
	}
	temp, tempErr := os.MkdirTemp("", "botsteam-missing-")
	if tempErr != nil {
		return "", "", cleanup, tempErr
	}
	return temp, filepath.Clean(p.RootPath), func() { _ = os.RemoveAll(temp) }, nil
}

// missingSession rebinds a Run's Pi history to the project folder after the
// Run used a temporary CWD. root is empty for every normal Run.
type missingSession struct{ root, cwd string }

// remember keeps the folder recorded in existing history, unless an earlier
// interrupted run left a temporary CWD there.
func (m *missingSession) remember(file string) {
	if m.root == "" || file == "" {
		return
	}
	if cwd, err := sessionHeaderCwd(file); err == nil && filepath.IsAbs(cwd) && !strings.HasPrefix(filepath.Base(cwd), "botsteam-missing-") {
		m.cwd = cwd
	}
}

func (m *missingSession) restore(plan *sessionPlan, taskID string) {
	if m.root == "" {
		return
	}
	if err := restoreMissingSession(plan.dir, plan.id, plan.file, m.cwd); err != nil {
		log.Printf("task %s: rebind session to %s: %v", taskID, m.cwd, err)
	}
}
