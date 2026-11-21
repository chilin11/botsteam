package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

// Reconnect: a project stores only its stable SSH authority. When that
// authority is offline we find the saved host profile whose pinned host key
// yields the same authority and connect again WITHOUT asking anything new:
// key profiles use their key file (passphrase from the credential vault);
// password profiles use the password saved after a successful login. Any step
// that needs a human
// decision (new host key, a first helper install, a password) stops and is
// reported so the UI can open the right dialog. The one automatic approval is a
// helper upgrade: after an App update the pinned host's existing private
// install directory only lacks the new verified helper release, which is added
// beside the old one without overwriting anything.

var errNeedsCredential = fmt.Errorf("%w: SSH login needs your password", remotessh.ErrOffline)

type reconnectDecision struct{ ConnectionID, Stage string }

func (e *reconnectDecision) Error() string {
	return "SSH reconnect needs your decision in Settings (" + e.Stage + ")"
}
func (e *reconnectDecision) Unwrap() error { return remotessh.ErrOffline }

type reconnectCall struct {
	done chan struct{}
	err  error
}

type reconnectState struct {
	mu       sync.Mutex
	inflight map[string]*reconnectCall
	failed   map[string]time.Time
	lastErr  map[string]error
}

const (
	reconnectCooldown       = 20 * time.Second
	reconnectAttemptTimeout = 150 * time.Second
)

func (s *Server) profileForAuthority(ctx context.Context, authority string) (*store.SSHProfileRecord, sshProfileConfig, error) {
	svc := s.services.Remote
	records, err := s.store.ListSSHProfiles(ctx)
	if err != nil {
		return nil, sshProfileConfig{}, err
	}
	for i := range records {
		var config sshProfileConfig
		if json.Unmarshal(records[i].Config, &config) != nil {
			continue
		}
		config.Profile.ID = records[i].ID
		fingerprints, err := svc.Manager.KnownFingerprints(config.Profile)
		if err != nil {
			continue
		}
		for _, fp := range fingerprints {
			if StableAuthority(config.Profile, fp) == authority {
				return &records[i], config, nil
			}
		}
	}
	return nil, sshProfileConfig{}, fmt.Errorf("%w: no saved SSH host matches this project", remotessh.ErrOffline)
}

// reconnectAuthority brings authority back to READY if no new decision or
// secret is required. Concurrent callers share one attempt; a failure is
// remembered briefly so page loads do not hammer an unreachable host.
func (s *Server) reconnectAuthority(ctx context.Context, authority string, force bool) error {
	svc := s.services.Remote
	if svc == nil || svc.Manager == nil {
		return remotessh.ErrOffline
	}
	if _, _, err := svc.Connection(authority); err == nil {
		return nil
	}
	st := &svc.reconnect
	st.mu.Lock()
	if st.inflight == nil {
		st.inflight, st.failed, st.lastErr = map[string]*reconnectCall{}, map[string]time.Time{}, map[string]error{}
	}
	if call := st.inflight[authority]; call != nil {
		st.mu.Unlock()
		select {
		case <-call.done:
			return call.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if at, ok := st.failed[authority]; ok && !force && time.Since(at) < reconnectCooldown {
		err := st.lastErr[authority]
		st.mu.Unlock()
		return err
	}
	call := &reconnectCall{done: make(chan struct{})}
	st.inflight[authority] = call
	st.mu.Unlock()
	// The attempt outlives this request: other callers may be waiting on it.
	// Covers the Manager's whole connect budget, including a helper upgrade upload.
	attempt, cancel := context.WithTimeout(context.Background(), reconnectAttemptTimeout)
	call.err = s.reconnectWithRetry(attempt, authority)
	cancel()
	st.mu.Lock()
	delete(st.inflight, authority)
	if call.err != nil {
		st.failed[authority], st.lastErr[authority] = time.Now(), call.err
	} else {
		delete(st.failed, authority)
		delete(st.lastErr, authority)
	}
	st.mu.Unlock()
	close(call.done)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return call.err
}

// reconnectRetryDelays are brief waits for a host that is momentarily
// unreachable (Wi-Fi waking, VPN coming up). Only a failed TCP dial is retried;
// credentials, host keys and first installs never are.
var reconnectRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second}

// reconnectAttempt is one reconnect try; replaced only by tests.
var reconnectAttempt = (*Server).runReconnect

func (s *Server) reconnectWithRetry(ctx context.Context, authority string) error {
	err := reconnectAttempt(s, ctx, authority)
	for _, delay := range reconnectRetryDelays {
		if err == nil || !strings.Contains(err.Error(), "SSH TCP connection failed") {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		err = reconnectAttempt(s, ctx, authority)
	}
	return err
}

func (s *Server) runReconnect(ctx context.Context, authority string) error {
	svc := s.services.Remote
	_, config, err := s.profileForAuthority(ctx, authority)
	if err != nil {
		return err
	}
	credentials := remotessh.Credentials{}
	if config.AuthMethod == "key" {
		credentials.IdentityPath = config.IdentityFile
	}
	id, err := svc.Manager.Connect(context.Background(), config.Profile, credentials)
	if err != nil {
		return fmt.Errorf("%w: %v", remotessh.ErrOffline, err)
	}
	svc.mu.Lock()
	svc.profiles[id] = config.Profile
	svc.mu.Unlock()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	upgradeApproved := false
	for {
		status, _ := svc.Manager.Status(id)
		switch status.Stage {
		case "ready":
			got, _, _, err := svc.authorityOf(id)
			if err != nil || got != authority {
				return fmt.Errorf("%w: the SSH host identity no longer matches this project", remotessh.ErrOffline)
			}
			return nil
		case "awaiting_install":
			plan := status.Install
			if plan == nil || !plan.Upgrade {
				return &reconnectDecision{ConnectionID: id, Stage: status.Stage}
			}
			if !upgradeApproved {
				if err := svc.Manager.ApproveInstall(ctx, id, remotessh.InstallConsent{ManifestHash: plan.ManifestHash, Platform: plan.Platform}); err != nil {
					return fmt.Errorf("%w: helper update: %v", remotessh.ErrOffline, err)
				}
				upgradeApproved = true
			}
		case "awaiting_host_key":
			return &reconnectDecision{ConnectionID: id, Stage: status.Stage}
		case "error", "blocked", "lost", "disconnected":
			reason := status.Reason
			if config.AuthMethod != "key" && (strings.Contains(reason, "no saved SSH password") || strings.Contains(reason, "unable to authenticate")) {
				return errNeedsCredential
			}
			return fmt.Errorf("%w: %s", remotessh.ErrOffline, reason)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: reconnect timed out", remotessh.ErrOffline)
		case <-tick.C:
		}
	}
}

// handleSSHReconnect serves POST /api/ssh/reconnect {project_id}: an explicit
// user retry that bypasses the failure cool-down.
func (s *Server) handleSSHReconnect(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		ProjectID string `json:"project_id"`
	}
	if decode(r, &input) != nil {
		writeError(w, 400, "project_id required")
		return
	}
	p, remote := s.remoteFileProject(r, input.ProjectID)
	if !remote {
		writeError(w, 400, "not a remote SSH project")
		return
	}
	err := s.reconnectAuthority(r.Context(), p.Workspace.AuthorityID, true)
	var decision *reconnectDecision
	switch {
	case err == nil:
		writeJSON(w, 200, map[string]string{"status": "ready"})
	case errors.Is(err, errNeedsCredential):
		record, _, _ := s.profileForAuthority(r.Context(), p.Workspace.AuthorityID)
		out := map[string]any{"status": "needs_credential", "error": err.Error()}
		if record != nil {
			out["profile_id"] = record.ID
		}
		writeJSON(w, 409, out)
	case errors.As(err, &decision):
		writeJSON(w, 409, map[string]any{"status": "needs_decision", "connection_id": decision.ConnectionID, "stage": decision.Stage, "error": err.Error()})
	default:
		writeJSON(w, 502, map[string]any{"status": "offline", "error": err.Error()})
	}
}

// handleSSHSetupKey serves POST /api/ssh/connections/{id}/setup-key: switch a
// password profile to an app-owned key after an explicit user request.
func (s *Server) handleSSHSetupKey(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	var input struct {
		ProfileID string `json:"profile_id"`
		Revision  int    `json:"profile_revision"`
	}
	if decode(r, &input) != nil {
		writeError(w, 400, "profile_id and profile_revision required")
		return
	}
	svc, id := s.services.Remote, r.PathValue("id")
	status, ok := svc.Manager.Status(id)
	svc.mu.RLock()
	live := svc.profiles[id]
	svc.mu.RUnlock()
	if !ok || status.Stage != "ready" || live.ID != input.ProfileID {
		writeError(w, 409, "connect to this host with its password first")
		return
	}
	record, err := s.store.GetSSHProfile(r.Context(), input.ProfileID)
	if err != nil || record == nil {
		writeError(w, 404, "SSH profile unavailable")
		return
	}
	if record.Revision != input.Revision {
		writeError(w, 409, "SSH profile changed; reload before setting up passwordless login")
		return
	}
	var config sshProfileConfig
	if json.Unmarshal(record.Config, &config) != nil {
		writeError(w, 400, "invalid stored profile")
		return
	}
	config.Profile.ID = record.ID
	if config.Hostname != live.Hostname || config.Port != live.Port || config.User != live.User {
		writeError(w, 409, "the live connection belongs to a different host profile")
		return
	}
	if config.AuthMethod != "password" {
		writeError(w, 409, "this host already signs in with a key")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	key, passphrase, err := s.appClientKey(ctx, config.Profile, status.HostKey, record.ID)
	defer clear(passphrase)
	if err != nil {
		writeError(w, 500, "could not create the local SSH key: "+err.Error())
		return
	}
	result, err := svc.Manager.InstallAuthorizedKey(ctx, id, key.AuthorizedLine)
	if err != nil {
		remoteError(w, err)
		return
	}
	if err = svc.Manager.VerifyKeyLogin(ctx, config.Profile, key.Path, passphrase); err != nil {
		writeError(w, 502, "the key was added but a key-only login failed; the profile still uses the password: "+err.Error())
		return
	}
	// Preserve every other stored field; only the authentication changes.
	var raw map[string]any
	if json.Unmarshal(record.Config, &raw) != nil {
		writeError(w, 400, "invalid stored profile")
		return
	}
	raw["auth_method"], raw["identity_file"] = "key", key.Path
	updated, _ := json.Marshal(raw)
	record.Config = updated
	if err = s.store.SaveSSHProfile(r.Context(), record); err != nil {
		status := 400
		if errors.Is(err, store.ErrRemoteRevision) {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	svc.reconnect.mu.Lock()
	clear(svc.reconnect.failed)
	clear(svc.reconnect.lastErr)
	svc.reconnect.mu.Unlock()
	// The password is no longer needed; drop any remembered copy (best effort,
	// without holding this response on the desktop bridge).
	if svc.opts.Credentials != nil {
		scope := remotessh.CredentialScope(config.Profile, status.HostKey, "ssh-password", "")
		go func() {
			forget, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			_ = svc.opts.Credentials.Delete(forget, scope)
		}()
	}
	writeJSON(w, 200, map[string]any{"profile": record, "key_fingerprint": key.Fingerprint, "key_encrypted": key.Encrypted, "authorized_keys": result})
}

// appClientKey opens (or creates) the app-owned key for a profile. A locked or
// invalid existing key is never replaced. New keys require a durably saved
// vault passphrase; vault failures must not silently create unencrypted keys.
func (s *Server) appClientKey(ctx context.Context, p remotessh.Profile, hostKey, name string) (remotessh.ClientKey, []byte, error) {
	svc := s.services.Remote
	dir := filepath.Join(filepath.Dir(svc.opts.TrustFile), "keys")
	path, err := remotessh.ClientKeyPath(dir, name)
	if err != nil {
		return remotessh.ClientKey{}, nil, err
	}
	key, loadErr := remotessh.LoadClientKey(path, nil)
	if loadErr == nil {
		return key, nil, nil
	}
	if !errors.Is(loadErr, remotessh.ErrClientKeyLocked) && !errors.Is(loadErr, os.ErrNotExist) {
		return remotessh.ClientKey{}, nil, loadErr
	}
	if svc.opts.Credentials == nil {
		return remotessh.ClientKey{}, nil, credentialhost.ErrUnavailable
	}
	scope := remotessh.CredentialScope(p, hostKey, "ssh-key-passphrase", path)
	if errors.Is(loadErr, remotessh.ErrClientKeyLocked) {
		saved, err := svc.opts.Credentials.Get(ctx, scope)
		if err != nil {
			return remotessh.ClientKey{}, nil, fmt.Errorf("existing SSH key was preserved; unlock or allow BotsTeam Safe Storage in the system keychain, then retry: %w", err)
		}
		key, err := remotessh.LoadClientKey(path, []byte(saved))
		return key, []byte(saved), err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return remotessh.ClientKey{}, nil, err
	}
	passphrase := hex.EncodeToString(raw[:])
	clear(raw[:])
	if svc.opts.Credentials.Put(ctx, scope, passphrase) != "saved" {
		return remotessh.ClientKey{}, nil, fmt.Errorf("no SSH key was created; unlock or allow BotsTeam Safe Storage in the system keychain, then retry: %w", credentialhost.ErrUnavailable)
	}
	key, err = remotessh.CreateClientKey(dir, name, []byte(passphrase))
	return key, []byte(passphrase), err
}
