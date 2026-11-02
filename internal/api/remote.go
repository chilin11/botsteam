package api

import (
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/piruntime"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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
	consents    map[string]bool              // connection/epoch/provider/endpoint -> explicit disclosure
	forwardMu   sync.Mutex
	forwards    map[remoteForwardKey]*remotessh.Forward // Browser loopback forwards; see remote_forward.go
}

func NewRemoteService(opts remotessh.Options) (*RemoteService, error) {
	r := &RemoteService{authorities: map[string]string{}, profiles: map[string]remotessh.Profile{}, consents: map[string]bool{}}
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
	id, _, err := r.Connection(w.AuthorityID)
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

func consentKey(id string, epoch uint64, provider, endpoint string) string {
	return fmt.Sprintf("%s\x00%d\x00%s\x00%s", id, epoch, provider, endpoint)
}
func (r *RemoteService) providerApproved(id string, epoch uint64, provider, endpoint string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.consents[consentKey(id, epoch, provider, endpoint)]
}
func (r *RemoteService) forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.consents {
		if strings.HasPrefix(key, id+"\x00") {
			delete(r.consents, key)
		}
	}
	for authority, conn := range r.authorities {
		if conn == id {
			delete(r.authorities, authority)
		}
	}
}

type sshProfileConfig struct {
	remotessh.Profile
	Label        string `json:"label"`
	AuthMethod   string `json:"auth_method"`
	IdentityFile string `json:"identity_file"`
}

func (s *Server) remoteRoutes() {
	s.mux.HandleFunc("GET /api/ssh/profiles", s.handleSSHProfiles)
	s.mux.HandleFunc("POST /api/ssh/profiles", s.handleSSHProfiles)
	s.mux.HandleFunc("POST /api/ssh/connections", s.handleSSHConnect)
	s.mux.HandleFunc("GET /api/ssh/connections", s.handleSSHConnections)
	s.mux.HandleFunc("GET /api/ssh/connections/{id}", s.handleSSHStatus)
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/trust", s.handleSSHTrust)
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/install", s.handleSSHInstall)
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/directories", s.handleSSHDirectories)
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/directories/create", s.handleSSHCreateDirectory)
	s.mux.HandleFunc("GET /api/ssh/connections/{id}/activity", s.handleSSHActivity)
	s.mux.HandleFunc("GET /api/ssh/connections/{id}/providers", s.handleSSHProviders)
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/provider-consent", s.handleSSHProviderConsent)
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/disconnect", s.handleSSHDisconnect)
	s.mux.HandleFunc("GET /api/ssh/pi-archives", s.handleSSHPiArchives)
	s.mux.HandleFunc("POST /api/ssh/pi-archives", s.handleSSHPiArchives)
	s.mux.HandleFunc("POST /api/projects/open-remote", s.handleOpenRemote)
	s.mux.HandleFunc("GET /api/ssh/executions", func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.store.ListRemoteExecutions(r.Context(), "")
		if err != nil {
			writeError(w, 500, "remote execution state unavailable")
			return
		}
		writeJSON(w, 200, rows)
	})
	s.mux.HandleFunc("POST /api/ssh/executions/{id}/reconcile", s.handleSSHReconcile)
	s.mux.HandleFunc("POST /api/ssh/executions/{id}/acknowledge-cleanup", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Epoch    string `json:"epoch"`
			Verified bool   `json:"verified_externally"`
		}
		if decode(r, &input) != nil {
			writeError(w, 400, "explicit cleanup acknowledgement required")
			return
		}
		if err := s.engine.AcknowledgeRemoteCleanup(r.Context(), r.PathValue("id"), input.Epoch, input.Verified); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "externally_acknowledged", "note": "Not independently verified by the engine. Side effects were not rolled back."})
	})
}
func (s *Server) sshAvailable(w http.ResponseWriter) bool {
	if s.services.Remote == nil || s.services.Remote.Manager == nil {
		writeError(w, 503, "Remote SSH service unavailable; no external SSH fallback")
		return false
	}
	return true
}
func (s *Server) handleSSHProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		list, err := s.store.ListSSHProfiles(r.Context())
		if err != nil {
			writeError(w, 500, "could not read SSH profiles")
			return
		}
		writeJSON(w, 200, list)
		return
	}
	var record store.SSHProfileRecord
	if decode(r, &record) != nil {
		writeError(w, 400, "invalid profile record")
		return
	}
	var config sshProfileConfig
	if json.Unmarshal(record.Config, &config) != nil || config.Hostname == "" || config.User == "" || config.Port < 1 || config.Port > 65535 || (config.AuthMethod != "key" && config.AuthMethod != "password") {
		writeError(w, 400, "explicit host, user, port and authentication method required")
		return
	}
	if config.AuthMethod == "key" && !strings.HasPrefix(config.IdentityFile, "/") && !windowsAbsolute(config.IdentityFile) {
		writeError(w, 400, "choose an explicit absolute private key file; ~/.ssh is never scanned")
		return
	}
	if err := s.store.SaveSSHProfile(r.Context(), &record); err != nil {
		status := 400
		if errors.Is(err, store.ErrRemoteRevision) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, 200, record)
}
func windowsAbsolute(p string) bool {
	return len(p) > 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && p[2] == '\\'
}

type sshConnectionView struct {
	remotessh.ConnectionStatus
	AuthorityID      string `json:"authority_id,omitempty"`
	ProfileLabel     string `json:"profile_label,omitempty"`
	PiArchiveCached  bool   `json:"pi_archive_cached"`
	ValidationTarget string `json:"validation_target"`
}

func (s *Server) connectionView(status remotessh.ConnectionStatus) sshConnectionView {
	svc := s.services.Remote
	svc.mu.RLock()
	profile := svc.profiles[status.ID]
	svc.mu.RUnlock()
	view := sshConnectionView{ConnectionStatus: status, PiArchiveCached: remotessh.PiArchiveAvailable(svc.opts.PiArchivesDir, profile.OS+"/"+profile.Arch), ValidationTarget: remotessh.ValidationKey(profile)}
	if profile.Hostname != "" {
		view.ProfileLabel = fmt.Sprintf("%s@%s:%d", profile.User, profile.Hostname, profile.Port)
	}
	if authority, _, _, err := svc.authorityOf(status.ID); err == nil {
		view.AuthorityID = authority
	}
	return view
}
func (s *Server) handleSSHConnect(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		ProfileID  string `json:"profile_id"`
		Revision   int    `json:"profile_revision"`
		Credential string `json:"credential"`
	}
	if decode(r, &input) != nil || len(input.Credential) > 64*1024 {
		writeError(w, 400, "invalid SSH connection request")
		return
	}
	record, err := s.store.GetSSHProfile(r.Context(), input.ProfileID)
	if err != nil || record == nil {
		writeError(w, 404, "SSH profile unavailable")
		return
	}
	if input.Revision != record.Revision {
		writeError(w, 409, "SSH profile changed; reload before connecting")
		return
	}
	var config sshProfileConfig
	if json.Unmarshal(record.Config, &config) != nil {
		writeError(w, 400, "invalid stored profile")
		return
	}
	config.Profile.ID = record.ID
	credentials := remotessh.Credentials{}
	if config.AuthMethod == "key" {
		credentials.IdentityPath = config.IdentityFile
		credentials.Passphrase = []byte(input.Credential)
	} else {
		credentials.Password = []byte(input.Credential)
	}
	input.Credential = ""
	defer clear(credentials.Passphrase)
	defer clear(credentials.Password)
	svc := s.services.Remote
	// A successful POST outlives its request context; Manager.Close owns lifetime.
	id, err := svc.Manager.Connect(context.Background(), config.Profile, credentials)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	svc.mu.Lock()
	svc.profiles[id] = config.Profile
	svc.mu.Unlock()
	status, _ := svc.Manager.Status(id)
	writeJSON(w, 202, s.connectionView(status))
}
func (s *Server) handleSSHConnections(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	svc := s.services.Remote
	svc.mu.RLock()
	ids := make([]string, 0, len(svc.profiles))
	for id := range svc.profiles {
		ids = append(ids, id)
	}
	svc.mu.RUnlock()
	sort.Strings(ids)
	list := []sshConnectionView{}
	for _, id := range ids {
		if status, ok := svc.Manager.Status(id); ok && status.Stage != "disconnected" {
			list = append(list, s.connectionView(status))
		}
	}
	writeJSON(w, 200, list)
}
func (s *Server) handleSSHStatus(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	status, ok := s.services.Remote.Manager.Status(r.PathValue("id"))
	if !ok {
		writeError(w, 404, "connection not found")
		return
	}
	writeJSON(w, 200, s.connectionView(status))
}
func (s *Server) handleSSHTrust(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		AttemptID   string `json:"attempt_id"`
		ChallengeID string `json:"challenge_id"`
		Fingerprint string `json:"fingerprint"`
		Accept      *bool  `json:"accept"`
	}
	if decode(r, &input) != nil || input.Accept == nil || input.AttemptID != r.PathValue("id") {
		writeError(w, 400, "explicit matching trust challenge required")
		return
	}
	if err := s.services.Remote.Manager.RespondTrust(remotessh.TrustDecision{AttemptID: input.AttemptID, ChallengeID: input.ChallengeID, Fingerprint: input.Fingerprint, Accept: *input.Accept}); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) handleSSHInstall(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		Hash     string `json:"manifest_hash"`
		Platform string `json:"platform"`
	}
	if decode(r, &input) != nil {
		writeError(w, 400, "explicit install plan required")
		return
	}
	if err := s.services.Remote.Manager.ApproveInstall(r.Context(), r.PathValue("id"), remotessh.InstallConsent{ManifestHash: input.Hash, Platform: input.Platform}); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	writeJSON(w, 202, map[string]bool{"accepted": true})
}

// handleSSHPiArchives lists or explicitly downloads the pinned official Pi asset.
func (s *Server) handleSSHPiArchives(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	dir := s.services.Remote.opts.PiArchivesDir
	if r.Method == "GET" {
		list := []map[string]any{}
		for _, asset := range remotessh.OfficialPiManifest() {
			platform := asset.OS + "/" + asset.Arch
			list = append(list, map[string]any{"platform": platform, "name": asset.Name, "bytes": asset.Bytes, "sha256": asset.SHA256, "url": remotessh.PiReleaseBase + asset.Name, "cached": remotessh.PiArchiveAvailable(dir, platform)})
		}
		writeJSON(w, 200, map[string]any{"version": remotessh.PiVersion, "assets": list})
		return
	}
	var input struct {
		Platform string `json:"platform"`
		Confirm  bool   `json:"confirm_download"`
	}
	if decode(r, &input) != nil || !input.Confirm {
		writeError(w, 400, "explicit confirmation of the pinned official download required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 10 * time.Minute}
	asset, err := remotessh.FetchOfficialPi(ctx, client, dir, input.Platform)
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"platform": input.Platform, "name": asset.Name, "sha256": asset.SHA256, "cached": true})
}
func (s *Server) handleSSHDirectories(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		Path string `json:"path"`
	}
	if decode(r, &input) != nil {
		writeError(w, 400, "remote directory path required")
		return
	}
	id := r.PathValue("id")
	_, _, profile, err := s.services.Remote.authorityOf(id)
	if err != nil {
		remoteError(w, err)
		return
	}
	// Empty means the SSH account's real home, resolved by the remote helper.
	// Never substitute a local HOME or the filesystem root.
	result, err := s.services.Remote.Manager.Browse(r.Context(), id, input.Path)
	if err != nil {
		remoteError(w, err)
		return
	}
	writeJSON(w, 200, directoryView(result, profile.OS))
}

func directoryView(result remotessh.BrowseResult, remoteOS string) map[string]any {
	separator := "/"
	if remoteOS == "windows" {
		separator = `\`
	}
	list := []map[string]any{}
	for _, name := range result.Entries {
		list = append(list, map[string]any{"name": name, "directory": true, "path": strings.TrimRight(result.Path, `/\`) + separator + name})
	}
	return map[string]any{"path": result.Path, "parent": result.Parent, "entries": list}
}

// POST /api/ssh/connections/{id}/directories/create {path, name}: the remote
// picker's "New Folder". Creates exactly one folder; returns its listing.
func (s *Server) handleSSHCreateDirectory(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if decode(r, &input) != nil || input.Path == "" || strings.TrimSpace(input.Name) == "" {
		writeError(w, 400, "parent directory and folder name required")
		return
	}
	id := r.PathValue("id")
	_, _, profile, err := s.services.Remote.authorityOf(id)
	if err != nil {
		remoteError(w, err)
		return
	}
	result, err := s.services.Remote.Manager.MakeDirectory(r.Context(), id, input.Path, strings.TrimSpace(input.Name))
	if err != nil {
		remoteError(w, err)
		return
	}
	writeJSON(w, 200, directoryView(result, profile.OS))
}
func (s *Server) handleOpenRemote(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		ConnectionID string `json:"connection_id"`
		Path         string `json:"path"`
	}
	if decode(r, &input) != nil || input.Path == "" {
		writeError(w, 400, "remote connection and directory required")
		return
	}
	io, profile, err := s.services.Remote.openPath(r.Context(), input.ConnectionID, input.Path)
	if err != nil {
		remoteError(w, err)
		return
	}
	defer io.Close()
	ref := io.Ref()
	target := &core.WorkspaceRef{Kind: core.WorkspaceSSH, AuthorityID: ref.AuthorityID, CanonicalRoot: ref.CanonicalRoot, RootIdentity: ref.RootIdentity, OS: ref.RemoteOS, Arch: profile.Arch, PathFlavor: ref.PathFlavor}
	if err = target.Validate(); err != nil {
		remoteError(w, err)
		return
	}
	s.projectMu.Lock()
	defer s.projectMu.Unlock()
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeError(w, 500, "project lookup failed")
		return
	}
	for _, project := range projects {
		if target.SameTarget(project.Workspace) {
			writeJSON(w, 200, project)
			return
		}
	}
	parts := strings.FieldsFunc(ref.CanonicalRoot, func(r rune) bool { return r == '/' || r == '\\' })
	name := ref.CanonicalRoot
	if len(parts) > 0 {
		name = parts[len(parts)-1]
	}
	name = name + " · " + profile.User + "@" + profile.Hostname
	project := &core.Project{ID: core.NewID("proj"), Name: name, Mode: core.ModeLeader, DefaultEmployeeID: "bot_backend_senior", LeaderEmployeeID: "bot_leader", SettingsJSON: "{}", Workspace: target}
	if err = s.store.UpsertProject(r.Context(), project); err != nil {
		writeError(w, 500, "could not save remote project: "+err.Error())
		return
	}
	writeJSON(w, 201, project)
}

// handleSSHProviders lists what a remote Run would disclose, per Provider.
func (s *Server) handleSSHProviders(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	id := r.PathValue("id")
	_, status, _, err := s.services.Remote.authorityOf(id)
	if err != nil {
		remoteError(w, err)
		return
	}
	mf, err := piruntime.ReadModelsFile(s.agentDir())
	if err != nil {
		writeJSON(w, 200, []any{})
		return
	}
	names := make([]string, 0, len(mf.Providers))
	for name := range mf.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	list := []map[string]any{}
	for _, name := range names {
		item := map[string]any{"provider_id": name}
		models := mf.Providers[name].Models
		if len(models) == 0 {
			item["exportable"], item["reason"] = false, "no listed models"
		} else if snapshot, e := piruntime.ExportRemoteProvider(s.agentDir(), name, models[0].ID); e != nil {
			item["exportable"], item["reason"] = false, e.Error()
		} else {
			item["exportable"], item["base_url"], item["api"], item["has_secret"] = true, snapshot.BaseURL, snapshot.API, snapshot.HasSecret
			item["approved"] = s.services.Remote.providerApproved(id, status.Epoch, name, snapshot.BaseURL)
			clear(snapshot.Env)
		}
		list = append(list, item)
	}
	writeJSON(w, 200, list)
}
func (s *Server) handleSSHProviderConsent(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		ProviderID string `json:"provider_id"`
		BaseURL    string `json:"base_url"`
		Accept     *bool  `json:"accept"`
		Epoch      uint64 `json:"expected_epoch"`
	}
	if decode(r, &input) != nil || input.Accept == nil || input.ProviderID == "" || input.BaseURL == "" {
		writeError(w, 400, "explicit Provider, endpoint and decision required")
		return
	}
	id := r.PathValue("id")
	_, status, _, err := s.services.Remote.authorityOf(id)
	if err != nil {
		remoteError(w, err)
		return
	}
	if status.Epoch != input.Epoch {
		writeError(w, 409, "connection epoch changed; review the disclosure again")
		return
	}
	key := consentKey(id, status.Epoch, input.ProviderID, input.BaseURL)
	s.services.Remote.mu.Lock()
	if *input.Accept {
		s.services.Remote.consents[key] = true
	} else {
		delete(s.services.Remote.consents, key)
	}
	s.services.Remote.mu.Unlock()
	audit, _ := json.Marshal(map[string]any{"connection_id": id, "epoch": status.Epoch, "provider_id": input.ProviderID, "base_url": input.BaseURL, "accept": *input.Accept})
	_, _ = s.store.RecordEvent(r.Context(), "", "", "ssh_provider_disclosure", string(audit))
	writeJSON(w, 200, map[string]bool{"approved": *input.Accept})
}
func (s *Server) sshActivity(ctx context.Context, id string) ([]core.Task, int, error) {
	service := s.services.Remote
	authority, _, _, err := service.authorityOf(id)
	if err != nil {
		return nil, 0, err
	}
	projects, err := s.store.ListProjects(ctx)
	if err != nil {
		return nil, 0, err
	}
	tasks := []core.Task{}
	for _, project := range projects {
		if remoteProject(&project) && project.Workspace.AuthorityID == authority {
			active, e := s.store.ListActiveTasksByProject(ctx, project.ID)
			if e != nil {
				return nil, 0, e
			}
			tasks = append(tasks, active...)
		}
	}
	rows, err := s.store.ListRemoteExecutions(ctx, authority)
	if err != nil {
		return nil, 0, err
	}
	unknown := 0
	for _, row := range rows {
		if row.State == "unknown" {
			unknown++
		}
	}
	return tasks, unknown, nil
}
func (s *Server) handleSSHActivity(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	tasks, unknown, err := s.sshActivity(r.Context(), r.PathValue("id"))
	if err != nil {
		remoteError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"active_count": len(tasks), "unknown_count": unknown, "tasks": tasks})
}
func (s *Server) handleSSHDisconnect(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		Epoch uint64 `json:"expected_epoch"`
		Mode  string `json:"mode"`
		Ack   bool   `json:"acknowledge_unknown"`
	}
	if decode(r, &input) != nil || (input.Mode != "stop" && input.Mode != "transport_only") {
		writeError(w, 400, "explicit disconnect mode and epoch required")
		return
	}
	status, ok := s.services.Remote.Manager.Status(r.PathValue("id"))
	if !ok || status.Epoch != input.Epoch {
		writeError(w, 409, "connection epoch changed")
		return
	}
	var tasks []core.Task
	unknown := 0
	if status.Stage == "ready" {
		var err error
		if tasks, unknown, err = s.sshActivity(r.Context(), status.ID); err != nil {
			remoteError(w, err)
			return
		}
	}
	if input.Mode == "transport_only" && (len(tasks) > 0 || unknown > 0) && !input.Ack {
		writeError(w, 409, "explicit acknowledgement of possible remote processes required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if input.Mode == "stop" {
		for _, task := range tasks {
			if err := s.engine.CancelTask(ctx, task.ID); err != nil {
				writeError(w, 409, "stop not confirmed: "+err.Error())
				return
			}
		}
		if len(tasks) > 0 {
			if _, unknown, _ = s.sshActivity(ctx, status.ID); unknown > 0 {
				writeError(w, 409, "remote cleanup remains unconfirmed; connection kept open")
				return
			}
		}
	}
	err := s.services.Remote.Manager.Disconnect(ctx, status.ID, input.Epoch, input.Mode == "transport_only")
	if err != nil && !errors.Is(err, remotessh.ErrCleanupUnknown) {
		remoteError(w, err)
		return
	}
	s.services.Remote.forget(status.ID)
	status, _ = s.services.Remote.Manager.Status(status.ID)
	if err != nil {
		status.Reason = "Transport closed only; remote cleanup is unconfirmed"
	}
	writeJSON(w, 200, status)
}

// handleSSHReconcile asks the CURRENT helper of the same verified authority for
// the persisted, fenced cleanup receipt of an unknown execution. Only a positive
// receipt clears quarantine; anything else leaves the execution unknown.
func (s *Server) handleSSHReconcile(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	rows, err := s.store.ListRemoteExecutions(r.Context(), "")
	if err != nil {
		writeError(w, 500, "remote execution state unavailable")
		return
	}
	for _, row := range rows {
		if row.RunID != r.PathValue("id") || row.State != "unknown" {
			continue
		}
		id, _, err := s.services.Remote.Connection(row.AuthorityID)
		if err != nil {
			remoteError(w, err)
			return
		}
		epoch, nonce, ok := splitRemoteEpoch(row.Epoch)
		if !ok {
			writeError(w, 409, "execution fence is not reconcilable")
			return
		}
		receipt, err := s.services.Remote.Manager.ReadReceipt(r.Context(), id, row.RunID, nonce, epoch)
		if err != nil {
			writeError(w, 409, "no confirmed cleanup receipt; execution remains quarantined")
			return
		}
		raw, _ := json.Marshal(receipt)
		if err = s.engine.ResolveRemoteCleanup(r.Context(), row.RunID, row.Epoch, raw); err != nil {
			writeError(w, 409, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"status": "engine_verified_receipt", "receipt": receipt})
		return
	}
	writeError(w, 404, "unknown remote execution not found")
}
func splitRemoteEpoch(v string) (uint64, string, bool) {
	epoch, nonce, ok := strings.Cut(v, ":")
	n, err := strconv.ParseUint(epoch, 10, 64)
	return n, nonce, ok && err == nil && len(nonce) >= 32
}
func remoteError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, remotessh.ErrOffline):
		status = 503
	case errors.Is(err, remotessh.ErrConflict):
		status = 409
	case errors.Is(err, remotessh.ErrVersionRequired):
		status = 428
	case errors.Is(err, remotessh.ErrEscape), errors.Is(err, remotessh.ErrPermission):
		status = 403
	case errors.Is(err, remotessh.ErrNotFound):
		status = 404
	case errors.Is(err, store.ErrRemoteQuarantined):
		status = 409
	}
	writeError(w, status, fmt.Sprint(err))
}
func (s *Server) projectPermissionRoot(r *http.Request, id string) (string, error) {
	p, err := s.store.GetProject(r.Context(), id)
	if err != nil {
		return "", err
	}
	if remoteProject(p) {
		return permissions.RemoteRootKey(p.Workspace.AuthorityID, p.Workspace.RootIdentity), nil
	}
	root, err := s.projectRoot(r, id)
	if err != nil {
		return "", err
	}
	return canonicalProjectRoot(root)
}
