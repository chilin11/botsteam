package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type connection struct {
	mu       sync.Mutex
	status   ConnectionStatus
	profile  Profile
	ctx      context.Context
	cancel   context.CancelFunc
	trust    chan TrustDecision
	consent  chan InstallConsent
	ssh      *ssh.Client
	peer     *peer
	runs     map[string]*remoteTransport
	toolRuns map[string]*ToolRun
	forwards map[string]*Forward
}
type Manager struct {
	mu          sync.RWMutex
	opts        Options
	trust       *TrustStore
	connections map[string]*connection
	epoch       atomic.Uint64
}

// ValidationKey identifies a client/remote cell for reporting and opt-in tests,
// not a production allowlist that blocks other native SSH clients.
func ValidationKey(p Profile) string {
	return runtime.GOOS + "/" + runtime.GOARCH + "->" + TargetKey(p)
}

func TargetKey(p Profile) string { return p.OS + "/" + p.Arch + ":" + p.Shell }

func targetAvailable(opts Options, p Profile, clientOS, clientArch string) bool {
	if (clientOS != "darwin" && clientOS != "linux" && clientOS != "windows") || (clientArch != "amd64" && clientArch != "arm64") || p.OS == "windows" {
		return false
	}
	cell := clientOS + "/" + clientArch + "->" + TargetKey(p)
	return opts.SupportedTargets[TargetKey(p)] || opts.ValidatedTargets[cell] != ""
}
func NewManager(opts Options) (*Manager, error) {
	trust, e := OpenTrustStore(opts.TrustFile)
	if e != nil {
		return nil, e
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Minute
	}
	supported := map[string]bool{}
	for k, v := range opts.SupportedTargets {
		supported[k] = v
	}
	opts.SupportedTargets = supported
	gates := map[string]string{}
	for k, v := range opts.ValidatedTargets {
		gates[k] = v
	}
	opts.ValidatedTargets = gates
	return &Manager{opts: opts, trust: trust, connections: map[string]*connection{}}, nil
}
func (m *Manager) Connect(ctx context.Context, p Profile, credentials Credentials) (string, error) {
	if e := validateProfile(p); e != nil {
		return "", e
	}
	// Copies remain only in the handshake goroutine and are cleared on return.
	c := credentials
	c.Password = append([]byte(nil), credentials.Password...)
	c.PrivateKey = append([]byte(nil), credentials.PrivateKey...)
	c.Passphrase = append([]byte(nil), credentials.Passphrase...)
	if len(c.Password) > 64*1024 || len(c.PrivateKey) > 1<<20 || len(c.Passphrase) > 64*1024 {
		return "", errors.New("SSH credential size exceeded")
	}
	id := randomID()
	life, cancel := context.WithCancel(ctx)
	conn := &connection{ctx: life, cancel: cancel, profile: p, trust: make(chan TrustDecision, 1), consent: make(chan InstallConsent, 1), runs: map[string]*remoteTransport{}, forwards: map[string]*Forward{}}
	conn.status = ConnectionStatus{ID: id, ProfileID: p.ID, Epoch: m.epoch.Add(1), Stage: "verifying", Platform: p.OS + "/" + p.Arch}
	m.mu.Lock()
	if len(m.connections) >= 64 {
		m.pruneLocked()
	}
	if len(m.connections) >= 64 {
		m.mu.Unlock()
		cancel()
		return "", errors.New("SSH connection limit exceeded")
	}
	m.connections[id] = conn
	m.mu.Unlock()
	go m.connect(conn, c)
	return id, nil
}

// pruneLocked drops finished attempts (error/blocked/disconnected/lost) that own
// no Run, tool session or forward. A lost connection that still owns a Run is
// kept: that Run may need cleanup reconciliation. Without pruning idle lost
// connections, repeated network drops would exhaust the connection limit.
func (m *Manager) pruneLocked() {
	for id, c := range m.connections {
		c.mu.Lock()
		stage, owns := c.status.Stage, len(c.runs)+len(c.toolRuns)+len(c.forwards)
		c.mu.Unlock()
		if owns == 0 && (stage == "error" || stage == "blocked" || stage == "disconnected" || stage == "lost") {
			delete(m.connections, id)
		}
	}
}
func (m *Manager) Status(id string) (ConnectionStatus, bool) {
	m.mu.RLock()
	c := m.connections[id]
	m.mu.RUnlock()
	if c == nil {
		return ConnectionStatus{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.status
	if s.Challenge != nil {
		x := *s.Challenge
		x.KnownFingerprints = append([]string(nil), x.KnownFingerprints...)
		s.Challenge = &x
	}
	if s.Install != nil {
		x := *s.Install
		s.Install = &x
	}
	return s, true
}
func (m *Manager) update(c *connection, stage, reason string) {
	c.mu.Lock()
	c.status.Stage = stage
	c.status.Reason = reason
	id := c.status.ID
	c.mu.Unlock()
	if m.opts.OnStatus != nil {
		s, _ := m.Status(id)
		m.opts.OnStatus(s)
	}
}
func (m *Manager) get(id string) (*connection, error) {
	m.mu.RLock()
	c := m.connections[id]
	m.mu.RUnlock()
	if c == nil {
		return nil, ErrOffline
	}
	return c, nil
}
func (m *Manager) ready(id string) (*connection, error) {
	c, e := m.get(id)
	if e != nil {
		return nil, e
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status.Stage != "ready" || c.peer == nil {
		return nil, ErrOffline
	}
	return c, nil
}
func (m *Manager) RespondTrust(d TrustDecision) error {
	c, e := m.get(d.AttemptID)
	if e != nil {
		return e
	}
	c.mu.Lock()
	s := c.status
	ch := s.Challenge
	if s.Stage != "awaiting_host_key" || ch == nil || d.ChallengeID != ch.ChallengeID || d.Fingerprint != ch.Fingerprint || time.Now().After(ch.ExpiresAt) {
		c.mu.Unlock()
		return errors.New("expired or mismatched host-key challenge")
	}
	c.mu.Unlock()
	select {
	case c.trust <- d:
		return nil
	default:
		return errors.New("host-key decision already submitted")
	}
}
func (m *Manager) ApproveInstall(ctx context.Context, id string, consent InstallConsent) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	c, e := m.get(id)
	if e != nil {
		return e
	}
	c.mu.Lock()
	plan := c.status.Install
	stage := c.status.Stage
	c.mu.Unlock()
	if stage != "awaiting_install" || plan == nil || plan.ManifestHash != consent.ManifestHash || plan.Platform != consent.Platform {
		return errors.New("installation consent does not match current plan")
	}
	select {
	case c.consent <- consent:
		return nil
	default:
		return errors.New("installation consent already submitted")
	}
}
func wipe(b []byte) { clear(b) }
func (m *Manager) connect(c *connection, credentials Credentials) {
	defer wipe(credentials.Password)
	defer wipe(credentials.PrivateKey)
	defer wipe(credentials.Passphrase)
	ctx, cancel := context.WithTimeout(c.ctx, m.opts.Timeout)
	defer cancel()
	failure := func(e error) {
		stage := "error"
		if errors.Is(e, ErrHostKeyMismatch) || errors.Is(e, ErrHostKeyRevoked) {
			stage = "blocked"
		}
		m.update(c, stage, e.Error())
		c.cancel()
		c.mu.Lock()
		client := c.ssh
		c.mu.Unlock()
		if client != nil {
			client.Close()
		}
	}
	if credentials.IdentityPath != "" {
		if len(credentials.PrivateKey) > 0 || !filepath.IsAbs(credentials.IdentityPath) {
			failure(errors.New("choose exactly one explicit absolute identity path"))
			return
		}
		f, e := os.Open(credentials.IdentityPath)
		if e != nil {
			failure(errors.New("selected identity file unreadable"))
			return
		}
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
			f.Close()
			failure(errors.New("invalid selected identity file"))
			return
		}
		credentials.PrivateKey = make([]byte, st.Size())
		_, e = f.ReadAt(credentials.PrivateKey, 0)
		f.Close()
		if e != nil {
			wipe(credentials.PrivateKey)
			failure(errors.New("selected identity read failed"))
			return
		}
		defer wipe(credentials.PrivateKey)
	}
	var auth []ssh.AuthMethod
	var usedSecret, usedKind string
	var credentialRevision uint64
	defer func() { usedSecret = "" }()
	credential := func(kind string, supplied []byte) (string, error) {
		c.mu.Lock()
		fingerprint := c.status.HostKey
		c.mu.Unlock()
		if fingerprint == "" {
			return "", errors.New("SSH host identity is not verified")
		}
		if m.opts.Credentials != nil {
			credentialRevision = m.opts.Credentials.Revision(CredentialScope(c.profile, fingerprint, kind, credentials.IdentityPath))
		}
		value := string(supplied)
		if value == "" && m.opts.Credentials != nil {
			var err error
			value, err = m.opts.Credentials.Get(ctx, CredentialScope(c.profile, fingerprint, kind, credentials.IdentityPath))
			if err != nil {
				return "", fmt.Errorf("saved SSH credential could not be read; unlock or allow BotsTeam Safe Storage in the system keychain, then reconnect (existing keys are unchanged): %w", err)
			}
		}
		usedSecret, usedKind = value, kind
		return value, nil
	}
	if len(credentials.PrivateKey) > 0 {
		auth = append(auth, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			signer, e := privateKeySigner(credentials.PrivateKey, func() (string, error) {
				return credential("ssh-key-passphrase", credentials.Passphrase)
			})
			if e != nil {
				return nil, e
			}
			return []ssh.Signer{signer}, nil
		}))
	}
	if len(credentials.Password) > 0 || len(credentials.PrivateKey) == 0 && m.opts.Credentials != nil {
		attempted := false
		auth = append(auth, ssh.PasswordCallback(func() (string, error) {
			if attempted {
				return "", errors.New("SSH password was already attempted; no automatic retry")
			}
			attempted = true
			v, e := credential("ssh-password", credentials.Password)
			if e != nil {
				return "", e
			}
			if v == "" {
				return "", errors.New("no saved SSH password; enter the login password")
			}
			return v, nil
		}))
	}
	if len(auth) == 0 {
		failure(errors.New("explicit in-memory password or private key required"))
		return
	}
	target := net.JoinHostPort(c.profile.Hostname, strconv.Itoa(c.profile.Port))
	config := &ssh.ClientConfig{User: c.profile.User, Auth: auth, Timeout: 30 * time.Second, HostKeyCallback: func(host string, addr net.Addr, key ssh.PublicKey) error {
		if _, certificate := key.(*ssh.Certificate); certificate {
			return fmt.Errorf("%w: host_certificates_not_supported", ErrUnsupported)
		}
		known, unknown, e := m.trust.Check(target, addr, key)
		if e != nil {
			return e
		}
		if !unknown {
			c.mu.Lock()
			c.status.HostKey = ssh.FingerprintSHA256(key)
			c.mu.Unlock()
			return nil
		}
		ch := TrustChallenge{ChallengeID: randomID(), AttemptID: c.status.ID, Hop: 0, Target: target, Algorithm: key.Type(), Fingerprint: ssh.FingerprintSHA256(key), KnownFingerprints: known, ExpiresAt: time.Now().Add(time.Minute)}
		c.mu.Lock()
		c.status.Challenge = &ch
		c.mu.Unlock()
		m.update(c, "awaiting_host_key", "")
		accept := false
		if m.opts.OnTrust != nil {
			askCtx, stop := context.WithDeadline(ctx, ch.ExpiresAt)
			accept, e = m.opts.OnTrust(askCtx, ch)
			stop()
			if e != nil {
				return e
			}
		} else {
			timer := time.NewTimer(time.Until(ch.ExpiresAt))
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return errors.New("host-key trust challenge expired")
			case d := <-c.trust:
				accept = d.Accept
			}
		}
		if !accept {
			return errors.New("host-key trust rejected")
		}
		if time.Now().After(ch.ExpiresAt) {
			return errors.New("host-key trust challenge expired")
		}
		if e = m.trust.Accept(target, addr, key); e != nil {
			return e
		}
		c.mu.Lock()
		c.status.Challenge = nil
		c.status.HostKey = ch.Fingerprint
		c.mu.Unlock()
		m.update(c, "authenticating", "")
		return nil
	}}
	raw, e := (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "tcp", target)
	if e != nil {
		failure(errors.New("SSH TCP connection failed"))
		return
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	clientConn, chans, reqs, e := ssh.NewClientConn(raw, target, config)
	stop()
	if e != nil {
		raw.Close()
		failure(fmt.Errorf("SSH handshake failed: %w", e))
		return
	}
	if usedSecret != "" && m.opts.Credentials != nil {
		c.mu.Lock()
		fingerprint := c.status.HostKey
		c.mu.Unlock()
		state := m.opts.Credentials.PutAt(ctx, CredentialScope(c.profile, fingerprint, usedKind, credentials.IdentityPath), usedSecret, credentialRevision)
		c.mu.Lock()
		c.status.CredentialState = state
		c.mu.Unlock()
		usedSecret = ""
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	c.mu.Lock()
	c.ssh = client
	c.mu.Unlock()
	m.update(c, "checking", "")
	if c.profile.OS == "windows" {
		failure(fmt.Errorf("%w: windows_DACL_nofollow_CAS_and_native_PowerShell_validation_pending", ErrUnsupported))
		return
	}
	if e = checkRemotePlatform(ctx, client, c.profile); e != nil {
		failure(e)
		return
	}
	if !targetAvailable(m.opts, c.profile, runtime.GOOS, runtime.GOARCH) {
		failure(fmt.Errorf("%w: client_or_remote_capability_unavailable: %s", ErrUnsupported, ValidationKey(c.profile)))
		return
	}
	if e = m.install(ctx, c); e != nil {
		failure(e)
		return
	}
	m.update(c, "ready", "")
	go func() {
		e := client.Wait()
		c.mu.Lock()
		stage := c.status.Stage
		forward := make([]*Forward, 0, len(c.forwards))
		for _, f := range c.forwards {
			forward = append(forward, f)
		}
		p := c.peer
		c.mu.Unlock()
		for _, f := range forward {
			f.Close()
		}
		if p != nil {
			p.fail(ErrOffline)
		}
		if stage != "disconnected" {
			_ = e
			code := "transport_or_helper_closed"
			if p != nil {
				code = p.failureCode()
			}
			m.update(c, "lost", "SSH transport lost ("+code+"); active runs require cleanup reconciliation")
		}
	}()
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				ping, stop := context.WithTimeout(c.ctx, 5*time.Second)
				e := c.peer.call(ping, "", "heartbeat", struct{}{}, nil)
				stop()
				if e != nil {
					// A busy/slow request is not a dead transport. Match the helper's
					// receive-inactivity watchdog before declaring the connection lost.
					if c.peer.responsiveWithin(20 * time.Second) {
						continue
					}
					c.peer.fail(e)
					client.Close()
					return
				}
			}
		}
	}()
}

// Disconnect never turns transport close into a stopped claim. Normal mode
// requests every registered Run's fenced receipt; force mode returns unknown
// if ANY run has no matching positive receipt.
func (m *Manager) Disconnect(ctx context.Context, id string, expectedEpoch uint64, force bool) error {
	c, e := m.get(id)
	if e != nil {
		return e
	}
	c.mu.Lock()
	if c.status.Epoch != expectedEpoch {
		c.mu.Unlock()
		return errors.New("connection epoch changed")
	}
	runs := make([]*remoteTransport, 0, len(c.runs))
	for _, run := range c.runs {
		runs = append(runs, run)
	}
	tools := make([]*ToolRun, 0, len(c.toolRuns))
	for _, run := range c.toolRuns {
		tools = append(tools, run)
	}
	client := c.ssh
	c.mu.Unlock()
	var cleanup error
	for _, run := range runs {
		if force {
			if !run.confirmed() {
				cleanup = ErrCleanupUnknown
			}
		} else if e = run.Stop(ctx); e != nil {
			cleanup = errors.Join(cleanup, e)
		}
	}
	for _, run := range tools {
		if force {
			if !run.confirmed() {
				cleanup = ErrCleanupUnknown
			}
		} else if _, err := run.Stop(ctx); err != nil {
			cleanup = errors.Join(cleanup, err)
		}
	}
	if cleanup != nil && !force {
		return errors.Join(ErrCleanupUnknown, cleanup)
	}
	c.cancel()
	if client != nil {
		client.Close()
	}
	m.update(c, "disconnected", "")
	return cleanup
}
func (m *Manager) Close() error {
	m.mu.RLock()
	ids := make([]string, 0, len(m.connections))
	for id := range m.connections {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	var result error
	for _, id := range ids {
		s, _ := m.Status(id)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		result = errors.Join(result, m.Disconnect(ctx, id, s.Epoch, false))
		cancel()
	}
	return result
}
func marshal(v any) (json.RawMessage, error) { return json.Marshal(v) }
