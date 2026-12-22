package api

import (
	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
)

// RemoteService is local UI integration around the SSH Manager. It translates
// the Manager's per-connection IDs to a STABLE authority derived from the
// explicit host/port/user and the host key verified against the application
// trust store, so persisted projects survive reconnects without trusting any
// helper-supplied identity. Its Manager is never exposed to runtime frames.
type RemoteService struct {
	Manager     *remotessh.Manager
	opts        remotessh.Options
	mu          sync.RWMutex
	authorities map[string]string            // stable authority -> current connection ID
	profiles    map[string]remotessh.Profile // connection ID -> frozen profile
	forwardMu   sync.Mutex
	forwards    map[remoteForwardKey]*remotessh.Forward // Browser loopback forwards; see remote_forward.go
	localTools  map[string]*remoteToolBinding           // real local Run -> remote tools only; see remote_tools_rebind.go
	reconnect   reconnectState                          // see remote_reconnect.go
	// autoReconnect re-establishes an offline authority when no new decision or
	// secret is needed; wired by Server.ConfigureServices.
	autoReconnect func(ctx context.Context, authority string) error
}

type reconnectKey struct{}

// WithReconnect marks ctx as task execution: an offline SSH authority may be
// reconnected (no new decision or secret) before failing. UI reads stay fast
// and report the offline state instead.
func WithReconnect(ctx context.Context) context.Context {
	return context.WithValue(ctx, reconnectKey{}, true)
}

// ensure returns a READY connection for authority, reconnecting once if the
// caller is task execution and no human input is needed.
func (r *RemoteService) ensure(ctx context.Context, authority string) (string, remotessh.ConnectionStatus, error) {
	id, status, err := r.Connection(authority)
	if err == nil || r == nil || r.autoReconnect == nil || ctx.Value(reconnectKey{}) == nil {
		return id, status, err
	}
	if rerr := r.autoReconnect(ctx, authority); rerr != nil {
		return "", status, rerr
	}
	return r.Connection(authority)
}

func NewRemoteService(opts remotessh.Options) (*RemoteService, error) {
	if opts.Credentials == nil {
		opts.Credentials = credentialhost.New()
	}
	r := &RemoteService{authorities: map[string]string{}, profiles: map[string]remotessh.Profile{}, localTools: map[string]*remoteToolBinding{}}
	opts.OnStatus = r.onStatus
	manager, err := remotessh.NewManager(opts)
	if err != nil {
		return nil, err
	}
	r.Manager, r.opts = manager, opts
	return r, nil
}

func StableAuthority(p remotessh.Profile, hostKey string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(p.Hostname) + "\x00" + strconv.Itoa(p.Port) + "\x00" + p.User + "\x00" + hostKey))
	return "ssh-" + hex.EncodeToString(sum[:20])
}

func remoteProject(p *core.Project) bool { return p != nil && p.Workspace.IsRemote() }

func (r *RemoteService) onStatus(s remotessh.ConnectionStatus) {
	if s.Stage != "ready" || s.HostKey == "" {
		return
	}
	r.mu.Lock()
	if p, ok := r.profiles[s.ID]; ok {
		r.authorities[StableAuthority(p, s.HostKey)] = s.ID
	}
	r.mu.Unlock()
}

// authorityOf returns the stable authority of a READY connection.
func (r *RemoteService) authorityOf(id string) (string, remotessh.ConnectionStatus, remotessh.Profile, error) {
	if r == nil || r.Manager == nil {
		return "", remotessh.ConnectionStatus{}, remotessh.Profile{}, remotessh.ErrOffline
	}
	s, ok := r.Manager.Status(id)
	r.mu.RLock()
	p, known := r.profiles[id]
	r.mu.RUnlock()
	if !ok || !known || s.Stage != "ready" || s.HostKey == "" {
		return "", s, p, remotessh.ErrOffline
	}
	authority := StableAuthority(p, s.HostKey)
	r.mu.Lock()
	r.authorities[authority] = id
	r.mu.Unlock()
	return authority, s, p, nil
}

// Connection resolves a stable authority to its current READY connection.
func (r *RemoteService) Connection(authority string) (string, remotessh.ConnectionStatus, error) {
	if r == nil || r.Manager == nil {
		return "", remotessh.ConnectionStatus{}, remotessh.ErrOffline
	}
	r.mu.RLock()
	id := r.authorities[authority]
	r.mu.RUnlock()
	got, s, _, err := r.authorityOf(id)
	if err != nil || got != authority {
		return "", s, remotessh.ErrOffline
	}
	return id, s, nil
}

type stableWorkspace struct {
	remotessh.WorkspaceIO
	ref remotessh.WorkspaceRef
}

func (w stableWorkspace) Ref() remotessh.WorkspaceRef { return w.ref }

// ReadChunk forwards the optional raw-range reader of the wrapped workspace.
func (w stableWorkspace) ReadChunk(ctx context.Context, p string, offset int64, length int) (remotessh.FileChunk, error) {
	reader, ok := w.WorkspaceIO.(remotessh.ChunkReader)
	if !ok {
		return remotessh.FileChunk{}, remotessh.ErrHelperOutdated
	}
	return reader.ReadChunk(ctx, p, offset, length)
}

// WriteChunk forwards the optional upload writer of the wrapped workspace.
func (w stableWorkspace) WriteChunk(ctx context.Context, c remotessh.UploadChunk) error {
	writer, ok := w.WorkspaceIO.(remotessh.ChunkWriter)
	if !ok {
		return remotessh.ErrHelperOutdated
	}
	return writer.WriteChunk(ctx, c)
}

// PreviewService forwards the optional helper preview-service controller.
func (w stableWorkspace) PreviewService(ctx context.Context, op string, req remotessh.PreviewServiceRequest) (remotessh.PreviewServiceStatus, error) {
	controller, ok := w.WorkspaceIO.(remotessh.PreviewServiceController)
	if !ok {
		return remotessh.PreviewServiceStatus{}, remotessh.ErrHelperOutdated
	}
	return controller.PreviewService(ctx, op, req)
}

func (r *RemoteService) wrap(io remotessh.WorkspaceIO, authority string) remotessh.WorkspaceIO {
	ref := io.Ref()
	ref.AuthorityID = authority
	return stableWorkspace{WorkspaceIO: io, ref: ref}
}

// Workspace opens a persisted target only on its verified authority, and only
// if the helper observes the same canonical root and root identity.
func (r *RemoteService) Workspace(ctx context.Context, w *core.WorkspaceRef) (remotessh.WorkspaceIO, error) {
	if r == nil || r.Manager == nil || w == nil || !w.IsRemote() {
		return nil, remotessh.ErrOffline
	}
	id, _, err := r.ensure(ctx, w.AuthorityID)
	if err != nil {
		return nil, err
	}
	io, err := r.Manager.OpenWorkspace(ctx, id, remotessh.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: id, RemoteOS: w.OS, PathFlavor: w.PathFlavor, CanonicalRoot: w.CanonicalRoot, RootIdentity: w.RootIdentity})
	if err != nil {
		return nil, err
	}
	return r.wrap(io, w.AuthorityID), nil
}

func (r *RemoteService) openPath(ctx context.Context, id, path string) (remotessh.WorkspaceIO, remotessh.Profile, error) {
	authority, _, profile, err := r.authorityOf(id)
	if err != nil {
		return nil, profile, err
	}
	if path == "" {
		path = "/"
		if profile.OS == "windows" {
			path = `C:\`
		}
	}
	ref, err := r.Manager.Resolve(ctx, id, path)
	if err != nil {
		return nil, profile, err
	}
	io, err := r.Manager.OpenWorkspace(ctx, id, ref)
	if err != nil {
		return nil, profile, err
	}
	return r.wrap(io, authority), profile, nil
}

func (r *RemoteService) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for authority, conn := range r.authorities {
		if conn == id {
			delete(r.authorities, authority)
		}
	}
}
