package permissions

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"botsteam/internal/core"
)

// Root is the project's permission binding. ViewRoot is the host-verified
// execution view (possibly a managed worktree), or a verified RemoteRootKey.
type SideChatRegistration struct {
	ProjectID       string
	Employee        *core.Employee
	Root, ViewRoot  string
	BindingRevision int64
}

type sideChatAccess struct {
	read               bool
	view               string
	rootInfo, viewInfo os.FileInfo
}

func (r Run) IsSideChat() bool { return r.sideChat != nil }

func sideChatDirectory(root string) (os.FileInfo, error) {
	if !filepath.IsAbs(root) {
		return nil, ErrDenied
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != filepath.Clean(root) {
		return nil, ErrDenied
	}
	info, err := os.Lstat(real)
	if err != nil || !info.IsDir() {
		return nil, ErrDenied
	}
	return info, nil
}

func (b *Broker) RegisterSideChat(ctx context.Context, reg SideChatRegistration) (Run, string, func(), error) {
	emp := reg.Employee
	if ctx.Err() != nil || reg.ProjectID == "" || emp == nil || emp.ID == "" || !emp.IsEnabled() || emp.IsACPEmployee() || reg.BindingRevision < 0 {
		return Run{}, "", nil, ErrDenied
	}
	access := &sideChatAccess{view: reg.ViewRoot}
	if reg.ViewRoot != "" {
		if IsRemoteRootKey(reg.Root) {
			if reg.Root != reg.ViewRoot {
				return Run{}, "", nil, ErrDenied
			}
		} else {
			var err error
			if access.rootInfo, err = sideChatDirectory(reg.Root); err != nil {
				return Run{}, "", nil, err
			}
			if access.viewInfo, err = sideChatDirectory(reg.ViewRoot); err != nil {
				return Run{}, "", nil, err
			}
		}
		access.read = core.AllowsToolCapability(emp.ToolCapabilities, "files")
	}
	run := Run{RunID: randomID(), ProjectID: reg.ProjectID, EmployeeID: emp.ID, Root: reg.Root, BindingRevision: reg.BindingRevision, ToolCapabilities: []string{}, sideChat: access}
	if access.read {
		run.ToolCapabilities = []string{"files"}
	}
	token, release := b.Register(ctx, run)
	registered, err := b.Lookup(token)
	if err != nil || registered.BindingRevision != reg.BindingRevision {
		release()
		return Run{}, "", nil, ErrInactive
	}
	return registered, token, release, nil
}

// The caller supplies a fresh Bot and re-resolved view on each read, then
// confines file access to that same root. Never consult task/Run grants or Ask.
func (b *Broker) AuthorizeSideChatRead(run Run, emp *core.Employee, viewRoot, relative string) error {
	if !run.IsSideChat() || !run.AllowsTool("read") || emp == nil || !emp.IsEnabled() || emp.IsACPEmployee() || !core.AllowsToolCapability(emp.ToolCapabilities, "files") {
		return ErrDenied
	}
	if !fs.ValidPath(relative) || relative == "." || strings.ContainsAny(relative, "\\:\x00") || ClassifyPath(relative) != PathNormal {
		return ErrDenied
	}
	a := run.sideChat
	if viewRoot != a.view {
		return ErrDenied
	}
	if !IsRemoteRootKey(run.Root) {
		root, err := sideChatDirectory(run.Root)
		if err != nil || !os.SameFile(root, a.rootInfo) {
			return ErrDenied
		}
		view, err := sideChatDirectory(viewRoot)
		if err != nil || !os.SameFile(view, a.viewInfo) {
			return ErrDenied
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	live, ok := b.activeRunLocked(run)
	if !ok || live.EmployeeID != emp.ID || live.BindingRevision != run.BindingRevision || live.registration != run.registration {
		return ErrInactive
	}
	policy, err := b.policyStateLocked(live.ProjectID, live.Root)
	if err != nil || policy.BindingRevision != live.BindingRevision || !slices.Contains(policy.Capabilities, "file_read") {
		return ErrDenied
	}
	return nil
}
