package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
	"botsteam/internal/safefile"
)

// ClientVersion is reported in ACP initialize; BotsTeam always identifies as itself.
var ClientVersion = "1.0"

// Never forwarded to agy: ambient Google/Gemini credentials or settings would
// silently change the account or auth method the user chose in Antigravity.
var removedEnv = map[string]bool{
	"GEMINI_API_KEY": true, "GOOGLE_API_KEY": true, "GOOGLE_APPLICATION_CREDENTIALS": true,
	"GOOGLE_CLOUD_PROJECT": true, "GOOGLE_CLOUD_LOCATION": true, "GOOGLE_CLOUD_QUOTA_PROJECT": true,
	"GOOGLE_GENAI_USE_VERTEXAI": true, "GCLOUD_PROJECT": true, "CLOUDSDK_CORE_PROJECT": true,
	"GEMINI_HOME": true, "AGY_ACP_CCPA_PROJECT": true, "AGY_ACP_ENABLE_OAUTH": true,
	"AGY_CLI_FORCE_FILE_TOKEN_STORAGE": true, "AGY_ACP_FORCE_FILE_STORAGE": true, "AGY_CLI_DISABLE_AUTO_UPDATE": true, "ELECTRON_RUN_AS_NODE": true,
	"PI_CODING_AGENT_DIR": true, "BOTSTEAM_RUN_TOKEN": true, "BOTSTEAM_BRIDGE_URL": true, "BOTSTEAM_SYSTEM_PROMPT": true,
}

type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > 64<<10 {
		r.buf = r.buf[len(r.buf)-64<<10:]
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}

type agentProc struct {
	sup           *process.Supervisor
	stdin         io.WriteCloser
	conn          *conn
	stderr        *ringBuffer
	tmp           string
	account       *Manager
	releaseLaunch func()
	sshBinding    string // absent for local tools; revoked before this process is stopped
	version       string
	// capabilities from initialize
	appendPrompt bool
	resume       bool
	close        bool
	logout       bool
}

func (m *Manager) command(args ...string) (*exec.Cmd, error) {
	path, _, err := m.Executable()
	if fn := m.root().testCommand; fn != nil {
		return fn(args...), nil
	}
	if err != nil {
		return nil, err
	}
	return exec.Command(path, m.agyArgs(nil, args...)...), nil
}

// acpAppDataDir is agy's data namespace inside the account profile, shared by
// local and SSH Runs (one sign-in, one native session store).
const acpAppDataDir = "antigravity-acp"

// agyArgs is the one launch line for every mode: optional global flags, then
// `acp` on this account's profile and app-data dir, then mode flags.
func (m *Manager) agyArgs(global []string, mode ...string) []string {
	args := append(append([]string{}, global...), "acp")
	// Darwin uses the documented agy defaults inside the leased HOME.
	if !m.darwinNativeProfile() {
		args = append(args, "--gemini-dir", m.profileDir(), "--app-data-dir", m.appDataDir())
	}
	args = append(args, "--disable-telemetry")
	return append(args, mode...)
}

// privateDir: an owner-only real directory (no group/other bits, not a link).
func privateDir(path string) bool {
	return safefile.CheckPrivateDir(path) == nil
}

func (m *Manager) environment(base []string, tmp string) []string {
	if base == nil {
		base = os.Environ()
	}
	var env []string
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(k)
		if removedEnv[upper] || strings.HasPrefix(upper, "BOTSTEAM_") || strings.HasPrefix(upper, "GOOGLE_") || strings.HasPrefix(upper, "GEMINI_") {
			continue
		}
		env = append(env, kv)
	}
	// agy's own docs use "true"; it unpacks ~1 GB per launch under TMPDIR.
	return append(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true", "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp, "NO_COLOR=1")
}

func (m *Manager) prepareAgentEnvironment(cmd *exec.Cmd, tmp, sshBinding string) error {
	cmd.Env = m.environment(cmd.Env, tmp)
	if sshBinding != "" {
		if sshBinding != filepath.Join(tmp, sshBindingFile) || !filepath.IsAbs(tmp) || !privateDir(tmp) {
			return errors.New("invalid SSH Run binding path")
		}
		if err := m.scopeSSHEnvironment(cmd, tmp); err != nil {
			return err
		}
	}
	if err := m.protect(cmd); err != nil {
		return err
	}
	// Windows account isolation strips every inherited BOTSTEAM_* variable.
	// Only reintroduce this Run's host-created binding after that sanitation.
	if sshBinding != "" {
		cmd.Env = append(cmd.Env, sshBindingEnv+"="+sshBinding)
	}
	return nil
}

// start launches `antigravity acp` in cwd and completes the ACP handshake.
func (m *Manager) start(ctx context.Context, cwd string, handler Handler) (*agentProc, error) {
	return m.startMode(ctx, cwd, handler, startOptions{})
}

// startOptions selects the launch mode and the client capabilities offered.
type startOptions struct {
	ssh, coordinator, delivery bool
	localTools                 bool
	quota                      bool
	elicitation                bool // the caller answers native questions (elicitation/create)
	onPhase                    func(phase string)
}

func (m *Manager) startMode(ctx context.Context, cwd string, handler Handler, opts startOptions) (*agentProc, error) {
	if err := m.preparePrivateRuntime(); err != nil {
		return nil, err
	}
	tmp, err := safefile.CreatePrivateDir(m.tempRoot(), "run-")
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	var sshBinding string
	if opts.ssh {
		cmd, err = m.sshCommandMode(cwd, tmp, opts.coordinator, opts.delivery)
		sshBinding = filepath.Join(tmp, sshBindingFile)
	} else if opts.quota {
		cwd = tmp
		cmd, err = m.command("--include-default-customizations=false", "--log-file", filepath.Join(tmp, "quota.log"))
		if err == nil {
			cmd.Env = append(quotaEnv(m.environment(cmd.Env, tmp), tmp, true), "TZ=UTC")
			err = m.scopeServiceEnvironment(cmd)
		}
	} else {
		cmd, err = m.command()
	}
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	cmd.Dir = cwd
	if err = m.prepareAgentEnvironment(cmd, tmp, sshBinding); err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	stderr := &ringBuffer{}
	cmd.Stderr = stderr
	var releaseLaunch func()
	if opts.ssh {
		releaseLaunch, err = pinSSHPolicy(cwd, tmp, opts.coordinator, opts.delivery)
		if err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			_ = os.RemoveAll(tmp)
			return nil, err
		}
	} else if opts.localTools && runtime.GOOS == "darwin" && m.managed() {
		releaseLaunch = prepareMacTools(cmd, tmp, os.Getenv("HOME"))
	}
	sup, err := m.startAccountProcess(cmd)
	if err != nil {
		if releaseLaunch != nil {
			releaseLaunch()
		}
		os.RemoveAll(tmp)
		if errors.Is(err, ErrIsolationUnverified) {
			return nil, err
		}
		return nil, errors.New("could not start the Antigravity runtime")
	}
	p := &agentProc{sup: sup, stdin: stdin, stderr: stderr, tmp: tmp, account: m, sshBinding: sshBinding, releaseLaunch: releaseLaunch}
	p.conn = m.newConn(stdout, stdin, handler)
	if opts.onPhase != nil {
		opts.onPhase("initializing_protocol")
	}
	if err = p.initialize(ctx, opts.elicitation); err != nil {
		return nil, errors.Join(err, p.stop())
	}
	return p, nil
}

func (p *agentProc) initialize(ctx context.Context, elicitation bool) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			Auth struct {
				Logout *struct{} `json:"logout"`
			} `json:"auth"`
			SessionCapabilities struct {
				Resume json.RawMessage `json:"resume"`
				Close  json.RawMessage `json:"close"`
			} `json:"sessionCapabilities"`
			Meta struct {
				Antigravity struct {
					SystemPrompt struct {
						Append bool `json:"append"`
					} `json:"systemPrompt"`
				} `json:"antigravity"`
			} `json:"_meta"`
		} `json:"agentCapabilities"`
		AgentInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
	}
	caps := map[string]any{"fs": map[string]bool{"readTextFile": false, "writeTextFile": false}, "terminal": false}
	if elicitation { // otherwise agy asks its questions in chat
		caps["elicitation"] = map[string]any{"form": map[string]any{}}
	}
	err := p.conn.Call(ctx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": caps,
		"clientInfo":         map[string]string{"name": "botsteam", "title": "BotsTeam", "version": ClientVersion},
	}, &res)
	if err != nil {
		return fmt.Errorf("Antigravity ACP did not start: %w", err)
	}
	if res.AgentInfo.Version != "" && !versionAtLeast(res.AgentInfo.Version, MinVersion) {
		return fmt.Errorf("Antigravity %s does not serve BotsTeam; update to %s or newer in Settings → Providers → Antigravity", res.AgentInfo.Version, MinVersion)
	}
	p.version = res.AgentInfo.Version
	p.appendPrompt = res.AgentCapabilities.Meta.Antigravity.SystemPrompt.Append
	p.resume = len(res.AgentCapabilities.SessionCapabilities.Resume) > 0
	p.close = len(res.AgentCapabilities.SessionCapabilities.Close) > 0
	p.logout = res.AgentCapabilities.Auth.Logout != nil
	return nil
}

func (p *agentProc) stop() error {
	_ = p.stdin.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	select {
	case <-p.sup.Done():
	case <-time.After(1500 * time.Millisecond):
	}
	err := p.sup.Stop(ctx)
	result := p.sup.CleanupError
	if release := p.releaseLaunch; release != nil {
		if err == nil {
			release()
		} else {
			// Keep the SSH policy or short temp path until the entire tree is gone.
			result = func() error {
				final := p.sup.CleanupError()
				if final == nil {
					release()
				} else {
					r := p.account.root()
					r.mu.Lock()
					r.runtimeQuarantine = append(r.runtimeQuarantine, release)
					r.mu.Unlock()
				}
				return final
			}
		}
	}
	p.account.cleanupAfterProcess(p.tmp, p.sup.Done(), result, err)
	return err
}

type sessionConfig struct {
	ConfigOptions []struct {
		ID           string          `json:"id"`
		Type         string          `json:"type"`
		Category     string          `json:"category"`
		CurrentValue json.RawMessage `json:"currentValue"`
	} `json:"configOptions"`
}

func (s sessionConfig) modelOption() (string, bool) {
	for _, option := range s.ConfigOptions {
		if option.ID == "model" && option.Type == "select" {
			var current string
			_ = json.Unmarshal(option.CurrentValue, &current)
			return current, true
		}
	}
	return "", false
}

// agy accepts legacy IDs with a reasoning suffix but reports the selected
// family and thought level separately. A matching family alone is not enough.
func (s sessionConfig) confirmsModel(requested string) bool {
	model, ok := s.modelOption()
	if !ok || model == "" {
		return false
	}
	if model == requested {
		return true
	}
	for _, option := range s.ConfigOptions {
		if option.Type == "select" && (option.Category == "thought_level" || option.ID == "thought_level") {
			var level string
			return json.Unmarshal(option.CurrentValue, &level) == nil && level != "" && model+"-"+level == requested
		}
	}
	return false
}

// newSessionResult is the subset of session/new BotsTeam reads.
type newSessionResult struct {
	sessionConfig
	SessionID string `json:"sessionId"`
	Models    struct {
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name"`
		} `json:"availableModels"`
		CurrentModelID string `json:"currentModelId"`
	} `json:"models"`
	Modes struct {
		CurrentModeID  string `json:"currentModeId"`
		AvailableModes []struct {
			ID string `json:"id"`
		} `json:"availableModes"`
	} `json:"modes"`
}

func (r newSessionResult) models() []Model {
	out := make([]Model, 0, len(r.Models.AvailableModels))
	for _, m := range r.Models.AvailableModels {
		if m.ModelID != "" {
			out = append(out, Model{ID: bound(m.ModelID, 128), Name: bound(m.Name, 128)})
		}
	}
	return out
}

func authRequired(err error) bool {
	var rerr *RPCError
	return errors.As(err, &rerr) && (rerr.Code == -32000 || strings.Contains(strings.ToLower(rerr.Message), "auth"))
}

// accountFromLogs reads agy's own local log (no network) for the signed-in email.
func (m *Manager) accountFromLogs() (string, error) {
	dir := filepath.Join(m.profileDir(), m.appDataDir(), "log")
	unreadable := func(err error) (string, error) {
		if m.host() == "windows" && !errors.Is(err, os.ErrNotExist) {
			return "", errUnsafeAccountLog
		}
		return "", nil
	}
	entries, closeDir, err := readAccountLogDir(dir)
	if err != nil {
		return unreadable(err)
	}
	defer closeDir()
	latest := ""
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "acp-server-") && e.Name() > latest {
			latest = e.Name()
		}
	}
	if latest == "" {
		return "", nil
	}
	f, err := openAccountLog(dir, latest)
	if err != nil {
		return unreadable(err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return unreadable(err)
	}
	const marker = "authenticated successfully as "
	if i := strings.LastIndex(string(raw), marker); i >= 0 {
		rest := string(raw[i+len(marker):])
		if j := strings.IndexAny(rest, " \r\n\t"); j >= 0 {
			rest = rest[:j]
		}
		if strings.Contains(rest, "@") && len(rest) <= 254 {
			return rest, nil
		}
	}
	return "", nil
}

// Refresh starts agy once (no prompt) to learn sign-in state and its model list.
// agy itself contacts Google as it does on every launch; BotsTeam sends nothing.
func (m *Manager) Refresh(ctx context.Context) (Status, error) {
	h, release, err := m.leaseAccountForRuntime(ctx, true)
	if err != nil {
		return m.Status(), err
	}
	defer release()
	return h.refreshLeased(ctx)
}

func (m *Manager) refreshLeased(ctx context.Context) (state Status, retErr error) {
	var err error
	cwd := filepath.Join(m.privateRoot(), "probe")
	if m.host() == "windows" && m.managed() {
		err = safefile.EnsurePrivateDir(cwd)
	} else {
		err = os.MkdirAll(cwd, 0o700)
	}
	if err != nil {
		return m.Status(), err
	}
	type commandsUpdate struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind     string `json:"sessionUpdate"`
			Commands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		} `json:"update"`
	}
	commands := make(chan commandsUpdate, 4)
	p, err := m.start(ctx, cwd, func(method string, raw json.RawMessage, _ func(any, *RPCError)) {
		var update commandsUpdate
		if method == "session/update" && json.Unmarshal(raw, &update) == nil && update.Update.Kind == "available_commands_update" && update.Update.Commands != nil {
			select {
			case commands <- update:
			default:
			}
		}
	})
	if err != nil {
		m.writeProbe(probeCache{CheckedAt: time.Now().UTC(), Error: bound(err.Error(), 300), Models: m.readProbe().Models})
		return m.Status(), err
	}
	defer func() {
		if err := p.stop(); err != nil {
			retErr = errors.Join(retErr, err)
			state = m.Status()
		}
	}()
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res newSessionResult
	err = p.conn.Call(callCtx, "session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}}, &res)
	cache := probeCache{CheckedAt: time.Now().UTC(), Models: []Model{}}
	switch {
	case err == nil:
		yes := true
		cache.SignedIn, cache.Models = &yes, res.models()
		cache.NativeBrowserVersion = p.version
		// AGY sends command discovery asynchronously, including after session/new.
		wait, stop := context.WithTimeout(callCtx, 2*time.Second)
		for res.SessionID != "" && cache.NativeBrowser == nil && wait.Err() == nil {
			select {
			case update := <-commands:
				if update.SessionID != res.SessionID {
					continue
				}
				found := false
				for _, cmd := range update.Update.Commands {
					found = found || cmd.Name == "browser"
				}
				cache.NativeBrowser = &found
			case <-wait.Done():
			case <-p.conn.done:
				stop()
			}
		}
		stop()
		cache.Account, err = m.accountFromLogs()
		if err != nil {
			cache.SignedIn, cache.Models, cache.NativeBrowser = nil, []Model{}, nil
			cache.Error = err.Error()
		}
		if p.close && res.SessionID != "" {
			if closeErr := p.conn.Call(callCtx, "session/close", map[string]any{"sessionId": res.SessionID}, nil); errors.Is(closeErr, ErrSuspended) {
				err = closeErr
			}
		}
	case authRequired(err):
		no := false
		cache.SignedIn = &no
		err = nil
	default:
		cache.Error = bound(err.Error(), 300)
	}
	// A model probe can discover an out-of-band sign-out or identity change.
	// Never reuse the previous identity's successful quota after that point.
	old := m.readProbe()
	if cache.SignedIn != nil && (!*cache.SignedIn || (old.Account != "" && !strings.EqualFold(old.Account, cache.Account))) {
		r := m.root()
		r.pool.mu.Lock()
		clearErr := m.clearQuotaLocked()
		r.pool.mu.Unlock()
		if clearErr != nil {
			err = errors.Join(err, clearErr)
		}
	}
	m.writeProbe(cache)
	return m.Status(), err
}
