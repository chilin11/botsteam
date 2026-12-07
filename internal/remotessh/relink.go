package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
)

const relinkResolveKind = "resolve_relink_v1"

// CheckRelinkPath validates absolute syntax in the remote OS's namespace. It
// deliberately never converts the path using the desktop's filepath package.
func CheckRelinkPath(remoteOS, path string) error {
	if len(path) == 0 || len(path) > 8192 || strings.ContainsAny(path, "\x00\r\n") {
		return ErrEscape
	}
	switch remoteOS {
	case "linux", "darwin":
		if path[0] == '/' && !strings.HasPrefix(path, "//") {
			return nil
		}
	case "windows":
		// The native helper excludes UNC and device namespaces as workspaces.
		if len(path) >= 3 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) &&
			path[1] == ':' && (path[2] == '\\' || path[2] == '/') && !strings.ContainsRune(path[2:], ':') {
			return nil
		}
	}
	return ErrEscape
}

// ResolveRelinkTarget attests a fresh filesystem identity on the already
// verified connection. Unlike normal Resolve, it must not return the cached
// name of a directory that has since been renamed. No legacy/desktop fallback.
func (m *Manager) ResolveRelinkTarget(ctx context.Context, id string, verified ConnectionStatus, path string) (WorkspaceRef, error) {
	if verified.ID != id || verified.HostKey == "" || verified.Stage != "ready" || verified.Epoch == 0 {
		return WorkspaceRef{}, ErrOffline
	}
	c, err := m.get(id)
	if err != nil {
		return WorkspaceRef{}, err
	}
	c.mu.Lock()
	peer, p, status := c.peer, c.profile, c.status
	c.mu.Unlock()
	if peer == nil || status.Epoch != verified.Epoch || status.HostKey != verified.HostKey || status.Stage != "ready" {
		return WorkspaceRef{}, ErrOffline
	}
	if err := CheckRelinkPath(p.OS, path); err != nil {
		return WorkspaceRef{}, err
	}
	var ref WorkspaceRef
	if err = peer.call(ctx, "", relinkResolveKind, struct {
		Path string `json:"path"`
	}{path}, &ref); err != nil {
		if err.Error() == "helper request kind forbidden" {
			return WorkspaceRef{}, ErrHelperOutdated
		}
		return WorkspaceRef{}, err
	}
	current, ok := m.Status(id)
	if !ok || current.HostKey != verified.HostKey || current.Epoch != verified.Epoch || current.Stage != "ready" {
		return WorkspaceRef{}, ErrOffline
	}
	flavor := "posix"
	if p.OS == "windows" {
		flavor = "windows"
	}
	if ref.Kind != "ssh" || ref.RemoteOS != p.OS || ref.PathFlavor != flavor || ref.AuthorityID != "" ||
		ref.RootIdentity == "" || len(ref.RootIdentity) > 1024 || CheckRelinkPath(p.OS, ref.CanonicalRoot) != nil {
		return WorkspaceRef{}, errors.New("invalid remote workspace identity")
	}
	ref.AuthorityID = id
	return ref, nil
}

// The ready/root-level helper dispatch maps relinkResolveKind to this method
// (never to the ordinary resolve cache). This is a pure check: no map entries,
// transport restarts, toolkit grants or file writes on the remote host.
func (s *helperServer) handleRelinkResolve(f frame) (json.RawMessage, error) {
	var input struct {
		Path string `json:"path"`
	}
	if f.Run != "" || decode(f.Body, &input) != nil || CheckRelinkPath(runtime.GOOS, input.Path) != nil {
		return nil, ErrEscape
	}
	w, err := OpenFileWorkspace(input.Path, s.private)
	if err != nil {
		return nil, notFound(err)
	}
	defer w.Close()
	return marshal(w.Ref())
}

// Use both name and identity in the *ordinary* resolve cache/lookup. A rename
// can preserve the inode, and old frozen snapshots must not be rewritten. The
// existing workspace cap still bounds the number of retained native handles.
func resolvedWorkspaceKey(ref WorkspaceRef) string {
	return ref.RootIdentity + "\x00" + ref.CanonicalRoot
}
