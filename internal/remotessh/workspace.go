package remotessh

import (
	"botsteam/internal/search"
	"context"
	"encoding/json"
	"errors"
	"sync"
)

type fileRequest struct {
	RunNonce  string              `json:"run_nonce,omitempty"`
	Operation string              `json:"operation,omitempty"`
	Limit     int                 `json:"limit,omitempty"`
	Target    string              `json:"target,omitempty"`
	Workspace WorkspaceRef        `json:"workspace"`
	Path      string              `json:"path"`
	Expected  string              `json:"expected,omitempty"`
	Content   string              `json:"content,omitempty"`
	Offset    int64               `json:"offset,omitempty"`
	Length    int                 `json:"length,omitempty"`
	Search    *search.GrepRequest `json:"search,omitempty"`
	Upload    *uploadFields       `json:"upload,omitempty"`
}
type uploadFields struct {
	Token  string `json:"token"`
	Data   []byte `json:"data,omitempty"`
	Total  int64  `json:"total"`
	SHA256 string `json:"sha256,omitempty"`
	Abort  bool   `json:"abort,omitempty"`
}
type remoteWorkspace struct {
	targetMu           sync.Mutex
	targetPath, target string
	c                  *connection
	ref                WorkspaceRef
	run                *ToolRun // nil for explicit user file APIs, frozen session for model tools
}

func (m *Manager) Resolve(ctx context.Context, id, absolute string) (WorkspaceRef, error) {
	c, e := m.ready(id)
	if e != nil {
		return WorkspaceRef{}, e
	}
	var ref WorkspaceRef
	e = c.peer.call(ctx, "", "resolve", struct {
		Path string `json:"path"`
	}{absolute}, &ref)
	if e != nil {
		return ref, e
	}
	if ref.Kind != "ssh" || ref.RemoteOS != c.profile.OS || ref.RootIdentity == "" {
		return WorkspaceRef{}, errors.New("invalid remote workspace identity")
	}
	ref.AuthorityID = id
	return ref, nil
}
func (m *Manager) OpenWorkspace(ctx context.Context, id string, ref WorkspaceRef) (WorkspaceIO, error) {
	if ref.Kind != "ssh" || ref.AuthorityID != id {
		return nil, errors.New("workspace authority mismatch")
	}
	observed, e := m.Resolve(ctx, id, ref.CanonicalRoot)
	if e != nil {
		return nil, e
	}
	if observed.RootIdentity != ref.RootIdentity || observed.CanonicalRoot != ref.CanonicalRoot {
		return nil, errors.New("workspace identity changed")
	}
	c, e := m.ready(id)
	if e != nil {
		return nil, e
	}
	return &remoteWorkspace{c: c, ref: observed}, nil
}
func (w *remoteWorkspace) Ref() WorkspaceRef { return w.ref }
func (w *remoteWorkspace) Close() error      { return nil }
func (w *remoteWorkspace) call(ctx context.Context, kind, p, expected, content string, out any) error {
	return w.request(ctx, kind, fileRequest{Workspace: w.ref, Path: p, Expected: expected, Content: content}, out)
}
func (w *remoteWorkspace) List(ctx context.Context, p string) ([]FileEntry, error) {
	var out []FileEntry
	kind := "list"
	if w.run != nil {
		kind = listCredentialSafe
	}
	e := w.call(ctx, kind, p, "", "", &out)
	if kind == listCredentialSafe && e != nil && e.Error() == "helper request kind forbidden" {
		e = ErrHelperOutdated
	}
	return out, e
}
func (w *remoteWorkspace) Read(ctx context.Context, p string) (FileSnapshot, error) {
	var out FileSnapshot
	e := w.call(ctx, "read", p, "", "", &out)
	return out, e
}
func (w *remoteWorkspace) Apply(ctx context.Context, p, v, content string) (FileSnapshot, error) {
	var out FileSnapshot
	e := w.call(ctx, "apply", p, v, content, &out)
	return out, e
}
func (w *remoteWorkspace) Diff(ctx context.Context, p, proposed string) (FileDiff, error) {
	var out FileDiff
	e := w.call(ctx, "diff", p, "", proposed, &out)
	return out, e
}
func (w *remoteWorkspace) Rules(ctx context.Context) ([]RuleSnapshot, error) {
	var out []RuleSnapshot
	e := w.call(ctx, "rules", "", "", "", &out)
	return out, e
}

// ReadChunk fetches one raw byte range; older helpers reject the request kind.
func (w *remoteWorkspace) ReadChunk(ctx context.Context, p string, offset int64, length int) (FileChunk, error) {
	var out FileChunk
	e := w.request(ctx, "read_chunk", fileRequest{Workspace: w.ref, Path: p, Offset: offset, Length: length}, &out)
	if e != nil && e.Error() == "helper request kind forbidden" {
		return out, ErrHelperOutdated
	}
	return out, e
}

// WriteChunk sends one upload piece (≤ MaxChunkBytes); older helpers reject the kind.
func (w *remoteWorkspace) WriteChunk(ctx context.Context, c UploadChunk) error {
	if len(c.Data) > MaxChunkBytes {
		return errors.New("upload chunk too large")
	}
	req := fileRequest{Workspace: w.ref, Path: c.Path, Offset: c.Offset, Upload: &uploadFields{Token: c.Token, Data: c.Data, Total: c.Total, SHA256: c.SHA256, Abort: c.Abort}}
	e := w.c.peer.call(ctx, "", "write_chunk", req, nil)
	if e != nil && e.Error() == "helper request kind forbidden" {
		return ErrHelperOutdated
	}
	return e
}

// Distinct frame kinds fail closed on helpers that only understand the old
// symlink-following search. Never retry those requests using the old kinds.
const grepNoFollow, findNoFollow = "grep_nofollow", "find_nofollow"
const grepCredentialSafe, findCredentialSafe, listCredentialSafe = "grep_credentials_v1", "find_credentials_v1", "list_credentials_v1"

// CredentialPathChecker checks only metadata in the pinned remote workspace.
// The new frame is necessary: older helpers cannot attest to this check.
type CredentialPathChecker interface {
	CheckCredentialPath(context.Context, string, bool) error
}

func (w *remoteWorkspace) CheckCredentialPath(ctx context.Context, p string, mayCreate bool) error {
	mode := "existing"
	if mayCreate {
		mode = "create"
	}
	if w.modern() {
		var stamp string
		if err := w.call(ctx, "credential_check_v1", p, mode, "", &stamp); err != nil {
			return err
		}
		if stamp == "" {
			return ErrUnsupported
		}
		w.targetMu.Lock()
		w.targetPath, w.target = p, stamp
		w.targetMu.Unlock()
		return nil
	}
	err := w.call(ctx, "credential_check_v1", p, mode, "", nil)
	if err != nil && err.Error() == "helper request kind forbidden" {
		return ErrHelperOutdated
	}
	return err
}

// Grep and Find run on the helper inside the frozen tool Run (when bound) so a
// stopped Run cannot keep reading; older helpers reject the request kind.
func (w *remoteWorkspace) Grep(ctx context.Context, req search.GrepRequest) (search.GrepResult, error) {
	var out search.GrepResult
	return out, w.search(ctx, grepCredentialSafe, req, &out)
}
func (w *remoteWorkspace) Find(ctx context.Context, req search.FindRequest) (search.FindResult, error) {
	var out search.FindResult
	return out, w.search(ctx, findCredentialSafe, search.GrepRequest{Pattern: req.Pattern, Path: req.Path, Limit: req.Limit}, &out)
}
func (w *remoteWorkspace) search(ctx context.Context, kind string, req search.GrepRequest, out any) error {
	e := w.request(ctx, kind, fileRequest{Workspace: w.ref, Search: &req}, out)
	if e != nil && e.Error() == "helper request kind forbidden" {
		return ErrHelperOutdated
	}
	return e
}
func decode(raw json.RawMessage, out any) error { return json.Unmarshal(raw, out) }

// BrowseResult lists only subdirectory names of one canonical absolute path.
// Browsing never registers a workspace, reads file contents or follows links.
type BrowseResult struct {
	Path    string   `json:"path"`
	Parent  string   `json:"parent,omitempty"`
	Entries []string `json:"entries"`
}

// MakeDirectory creates one folder inside an existing remote directory for the
// workspace picker and returns a listing of the new folder.
func (m *Manager) MakeDirectory(ctx context.Context, id, parent, name string) (BrowseResult, error) {
	c, e := m.ready(id)
	if e != nil {
		return BrowseResult{}, e
	}
	var out BrowseResult
	e = c.peer.call(ctx, "", "mkdir", struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}{parent, name}, &out)
	return out, e
}

func (m *Manager) Browse(ctx context.Context, id, absolute string) (BrowseResult, error) {
	c, e := m.ready(id)
	if e != nil {
		return BrowseResult{}, e
	}
	var out BrowseResult
	e = c.peer.call(ctx, "", "browse", struct {
		Path string `json:"path"`
	}{absolute}, &out)
	return out, e
}
