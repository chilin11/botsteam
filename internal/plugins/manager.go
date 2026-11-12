// Package plugins hosts explicitly enabled native plugins. Plugins are trusted
// local programs, NOT sandboxed code. Discovery never executes a program.
package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/permissions"
	"botsteam/internal/process"
)

const ProtocolVersion = 1
const maxBytes = 1 << 20

var validID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

type Tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Optional; schema.go documents the enforced JSON Schema subset.
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	schema      *schema
}
type Manifest struct {
	Protocol     int      `json:"protocol"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Description  string   `json:"description"`
	Command      string   `json:"command"`
	Args         []string `json:"args,omitempty"`
	Capabilities []string `json:"capabilities"`
	Tools        []Tool   `json:"tools"`
}
type Info struct {
	Manifest
	Enabled bool   `json:"enabled"`
	Digest  string `json:"digest"`
	Error   string `json:"error,omitempty"`
	// Bundled is "official" or "example" for packages shipped inside the app.
	Bundled string `json:"bundled,omitempty"`
	// UpdateAvailable means the installed copy differs from the copy shipped
	// with this app build (older, newer, modified or invalid).
	UpdateAvailable bool   `json:"update_available,omitempty"`
	BundledVersion  string `json:"bundled_version,omitempty"`
	dir             string
	executable      string
}
type Manager struct {
	mu      sync.Mutex
	root    string
	plugins map[string]Info
	enabled map[string]string
	broker  *permissions.Broker
	timeout time.Duration
	// Packages shipped inside this app build; see bundled.go.
	bundledSource string
	bundled       map[string]bundledPackage
}

func New(root string, broker *permissions.Broker) (*Manager, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	if resolvedRoot, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolvedRoot
	}
	m := &Manager{root: abs, plugins: map[string]Info{}, enabled: map[string]string{}, broker: broker, timeout: 45 * time.Second}
	raw, err := os.ReadFile(filepath.Join(abs, "enabled.json"))
	if err == nil {
		if err = json.Unmarshal(raw, &m.enabled); err != nil {
			return nil, fmt.Errorf("invalid plugin enable state: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if m.enabled == nil {
		m.enabled = map[string]string{}
	}
	if err = m.Reload(); err != nil {
		return nil, err
	}
	return m, nil
}
func (m *Manager) Root() string { return m.root }
func (m *Manager) inspect(dir string) (Info, error) {
	var info Info
	// Reject symlinked manifests, executables, and package directories.
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return info, errors.New("plugin directory must be a real directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return info, err
	}
	defer root.Close()
	st, err = root.Lstat("plugin.json")
	if err != nil || !st.Mode().IsRegular() {
		return info, errors.New("plugin.json must be a regular file")
	}
	file, err := root.Open("plugin.json")
	if err != nil {
		return info, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	file.Close()
	if err != nil || len(raw) > 64*1024 {
		return info, errors.New("manifest exceeds 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&info.Manifest); err != nil {
		return info, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return info, errors.New("trailing manifest data")
	}
	p := info.Manifest
	if p.Protocol != ProtocolVersion || !validID.MatchString(p.ID) || p.ID != filepath.Base(dir) || p.Name == "" || p.Version == "" || len(p.Description) > 2048 || len(p.Tools) == 0 || len(p.Tools) > 32 || len(p.Args) > 32 || len(p.Capabilities) > 16 {
		return info, errors.New("invalid plugin identity/protocol/size")
	}
	for _, capability := range p.Capabilities {
		if !permissions.ValidCapability(capability) {
			return info, fmt.Errorf("unknown capability %q", capability)
		}
	}
	seen := map[string]bool{}
	for i, tool := range p.Tools {
		if !validID.MatchString(tool.Name) || seen[tool.Name] || tool.Description == "" || len(tool.Description) > 1024 {
			return info, errors.New("invalid or duplicate plugin tool")
		}
		seen[tool.Name] = true
		if len(tool.InputSchema) > 0 {
			compiled, err := parseSchema(tool.InputSchema)
			if err != nil {
				return info, fmt.Errorf("tool %s: %w", tool.Name, err)
			}
			info.Manifest.Tools[i].schema = compiled
		}
	}
	if p.Command == "" || filepath.IsAbs(p.Command) || !filepath.IsLocal(p.Command) {
		return info, errors.New("command must be a package-relative executable")
	}
	execPath := filepath.Join(dir, p.Command)
	resolved, err := filepath.EvalSymlinks(execPath)
	if err != nil {
		return info, err
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return info, err
	}
	rel, err := filepath.Rel(resolvedDir, resolved)
	if err != nil || strings.HasPrefix(rel, "..") || rel == ".." {
		return info, errors.New("command escapes plugin directory")
	}
	st, err = root.Stat(p.Command)
	if err != nil || !st.Mode().IsRegular() || !commandExecutable(p.Command, st.Mode()) || st.Size() > 256<<20 {
		return info, errors.New("command must be executable, regular, and <=256 MiB")
	}
	executable, err := root.Open(p.Command)
	if err != nil {
		return info, err
	}
	defer executable.Close()
	h := sha256.New()
	h.Write(raw)
	if _, err = io.Copy(h, executable); err != nil {
		return info, err
	}
	info.Digest = hex.EncodeToString(h.Sum(nil))
	info.dir = dir
	info.executable = execPath
	return info, nil
}
func (m *Manager) Reload() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reloadLocked()
}
func (m *Manager) reloadLocked() error {
	entries, err := os.ReadDir(m.root)
	if err != nil {
		return err
	}
	found := map[string]Info{}
	for _, entry := range entries {
		if !entry.IsDir() || !validID.MatchString(entry.Name()) {
			continue
		}
		info, err := m.inspect(filepath.Join(m.root, entry.Name()))
		if err != nil {
			info.ID = entry.Name()
			info.Error = err.Error()
		}
		info.Enabled = err == nil && m.enabled[info.ID] == info.Digest
		if shipped, ok := m.bundled[info.ID]; ok {
			info.Bundled = shipped.Kind
			if err != nil || info.Digest != shipped.digest {
				info.UpdateAvailable, info.BundledVersion = true, shipped.version
			}
		}
		found[info.ID] = info
	}
	m.plugins = found
	return nil
}
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Info, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (m *Manager) Enable(id string, enable bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plugins[id]
	if !ok || p.Error != "" {
		return errors.New("valid plugin not found")
	}
	next := maps.Clone(m.enabled)
	if enable {
		current, err := m.inspect(p.dir)
		if err != nil || current.Digest != p.Digest {
			return errors.New("plugin changed; reload and inspect before enabling")
		}
		next[id] = p.Digest
	} else {
		delete(next, id)
	}
	if err := m.saveEnabledLocked(next); err != nil {
		return err
	}
	p.Enabled = enable
	m.plugins[id] = p
	return nil
}

// saveEnabledLocked publishes consent to the manager only after enabled.json
// was replaced, so a failed write never changes future in-memory consent.
func (m *Manager) saveEnabledLocked(next map[string]string) error {
	raw, _ := json.MarshalIndent(next, "", "  ")
	temp, err := os.CreateTemp(m.root, ".enabled-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(m.root, "enabled.json")); err != nil {
		return err
	}
	m.enabled = next
	return nil
}

type call struct {
	Protocol int             `json:"protocol"`
	CallID   string          `json:"call_id"`
	Tool     string          `json:"tool"`
	Args     json.RawMessage `json:"args"`
	Context  struct {
		ProjectID string `json:"project_id"`
		TaskID    string `json:"task_id"`
		Workspace string `json:"workspace"`
	} `json:"context"`
}
type response struct {
	Protocol int             `json:"protocol"`
	CallID   string          `json:"call_id"`
	Result   json.RawMessage `json:"result"`
	Error    string          `json:"error,omitempty"`
}

// boundedBuffer continues draining after overflow, but never retains excess data.
type boundedBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	left := maxBytes - b.Len()
	if len(p) > left {
		b.overflow = true
		p = p[:left]
	}
	_, _ = b.Buffer.Write(p)
	return n, nil
}
func (m *Manager) Call(ctx context.Context, run permissions.Run, callID, id, tool string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) > 128*1024 || !json.Valid(args) {
		return nil, errors.New("invalid or oversized plugin arguments")
	}
	m.mu.Lock()
	p, ok := m.plugins[id]
	m.mu.Unlock()
	if !ok || !p.Enabled || p.Error != "" {
		return nil, errors.New("plugin not enabled")
	}
	var declared *Tool
	for i := range p.Tools {
		if p.Tools[i].Name == tool {
			declared = &p.Tools[i]
		}
	}
	if declared == nil {
		return nil, errors.New("plugin tool not declared")
	}
	// Reject malformed calls before asking the user or starting a process.
	if declared.schema != nil {
		if err := declared.schema.validateArgs(args); err != nil {
			return nil, fmt.Errorf("invalid plugin arguments: %w (see input_schema from plugin_list)", err)
		}
	}
	if m.broker == nil {
		return nil, permissions.ErrDenied
	}
	if err := m.broker.Begin(ctx, run, callID); err != nil {
		return nil, err
	}
	defer m.broker.Release(run, callID)
	hash := sha256.Sum256(args)
	resource := fmt.Sprintf("%s@%s / %s; package=%s; args=%x", id, p.Version, tool, p.Digest, hash[:8])
	reason := "Native plugin runs with your OS account's rights, not in a sandbox. Arguments: " + permissions.SafeText(string(args), 1600)
	caps := append([]string{"plugin_execute"}, p.Capabilities...)
	asked := map[string]bool{}
	for _, capability := range caps {
		if asked[capability] {
			continue
		}
		asked[capability] = true
		if err := m.broker.Ask(ctx, run, capability, resource, reason); err != nil {
			return nil, err
		}
	}
	// Bind consent to the same manifest and executable, and observe disabling while waiting.
	current, err := m.inspect(p.dir)
	if err != nil || current.Digest != p.Digest {
		return nil, errors.New("plugin changed after consent; reload required")
	}
	m.mu.Lock()
	enabled := m.plugins[id].Enabled && m.enabled[id] == p.Digest
	m.mu.Unlock()
	if !enabled {
		return nil, errors.New("plugin disabled")
	}
	request := call{Protocol: ProtocolVersion, CallID: callID, Tool: tool, Args: args}
	request.Context.ProjectID = run.ProjectID
	request.Context.TaskID = run.TaskID
	request.Context.Workspace = run.Root
	raw, _ := json.Marshal(request)
	raw = append(raw, '\n')
	execCtx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	if run.Context != nil {
		stopRun := context.AfterFunc(run.Context, cancel)
		defer stopRun()
	}
	temp, err := os.MkdirTemp("", "botsteam-plugin-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	cmd := exec.Command(p.executable, p.Args...)
	cmd.Dir = p.dir
	cmd.Env = pluginEnvironment(temp)
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr boundedBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	supervisor, startErr := process.Start(cmd)
	if startErr != nil {
		return nil, startErr
	}
	stop := context.AfterFunc(execCtx, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = supervisor.Stop(ctx)
	})
	defer stop()
	err = supervisor.Wait()
	if cleanupErr := supervisor.CleanupError(); cleanupErr != nil {
		return nil, cleanupErr
	}
	if execCtx.Err() != nil {
		return nil, execCtx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("plugin failed: %w (stderr withheld)", err)
	}
	if stdout.overflow || stderr.overflow {
		return nil, errors.New("plugin output exceeds 1 MiB")
	}
	var reply response
	dec := json.NewDecoder(strings.NewReader(stdout.String()))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&reply); err != nil {
		return nil, fmt.Errorf("plugin protocol: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF || reply.Protocol != ProtocolVersion || reply.CallID != callID {
		return nil, errors.New("plugin response identity/protocol mismatch")
	}
	if reply.Error != "" {
		return nil, fmt.Errorf("plugin error: %s", permissions.SafeText(reply.Error, 1000))
	}
	if len(reply.Result) == 0 {
		return nil, errors.New("plugin result missing")
	}
	return reply.Result, nil
}
