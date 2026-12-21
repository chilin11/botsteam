package remotessh

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
)

// A preview service is ONE long-lived command per project (for example a dev
// server) that the user starts and stops from the Browser panel, or a local
// Bot starts through preview_service after the user approves that one start. It
// is not a task Run: it is not fenced or replayed,
// and its lifetime is bounded by its owner (the SSH connection for the helper,
// the backend process for local projects) and by an explicit stop.

// PreviewServiceRequest starts/stops/inspects the service of one workspace.
type PreviewServiceRequest struct {
	Workspace WorkspaceRef `json:"workspace"`
	Command   string       `json:"command,omitempty"`
	Port      int          `json:"port,omitempty"`
}

// PreviewServiceStatus reports what was actually observed. Running=false with
// Command set means the process exited (ExitCode) or was stopped.
type PreviewServiceStatus struct {
	Shell           string    `json:"shell"`
	Running         bool      `json:"running"`
	Command         string    `json:"command,omitempty"`
	Port            int       `json:"port,omitempty"`
	StartedAt       time.Time `json:"started_at,omitempty"`
	ExitCode        *int      `json:"exit_code,omitempty"`
	Stopped         bool      `json:"stopped,omitempty"`
	Output          string    `json:"output,omitempty"`
	OutputTruncated bool      `json:"output_truncated,omitempty"`
	Cleanup         string    `json:"cleanup,omitempty"` // confirmed | unknown after exit
}

// ErrPreviewServiceRunning rejects a second start for the same project.
var ErrPreviewServiceRunning = errors.New("a preview service is already running for this project; stop it first")

const previewTailBytes = 32 * 1024

// ValidatePreviewService bounds the user's command and optional port hint.
func ValidatePreviewService(command string, port int) error {
	command = strings.TrimSpace(command)
	if command == "" || len(command) > 4096 || strings.ContainsRune(command, 0) {
		return errors.New("preview service needs a command of at most 4096 bytes")
	}
	if port < 0 || port > 65535 {
		return errors.New("preview service port must be 1-65535")
	}
	return nil
}

type tailBuffer struct {
	mu        sync.Mutex
	data      []byte
	truncated bool
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if over := len(b.data) - previewTailBytes; over > 0 {
		b.data = append(b.data[:0:0], b.data[over:]...)
		b.truncated = true
	}
	return len(p), nil
}

// PreviewProcess supervises one preview service process group.
type PreviewProcess struct {
	command string
	port    int
	started time.Time
	sup     *process.Supervisor
	out     tailBuffer
	mu      sync.Mutex
	stopped bool
}

// StartPreviewProcess runs a user-approved command in the host's preview shell.
func StartPreviewProcess(root, command string, port int, env []string) (*PreviewProcess, error) {
	if err := ValidatePreviewService(command, port); err != nil {
		return nil, err
	}
	p := &PreviewProcess{command: strings.TrimSpace(command), port: port, started: time.Now().UTC()}
	cmd, err := previewCommand(p.command)
	if err != nil {
		return nil, err
	}
	cmd.Dir = root
	cmd.Env = env
	cmd.Stdout = &p.out
	cmd.Stderr = &p.out
	sup, err := process.Start(cmd)
	if err != nil {
		return nil, err
	}
	p.sup = sup
	return p, nil
}

// Running reports whether the supervised group is still alive.
func (p *PreviewProcess) Running() bool {
	select {
	case <-p.sup.Done():
		return false
	default:
		return true
	}
}

// Stop terminates the whole process group and waits for confirmation.
func (p *PreviewProcess) Stop(ctx context.Context) error {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	return p.sup.Stop(ctx)
}

// Status snapshots the observed state and recent output.
func (p *PreviewProcess) Status() PreviewServiceStatus {
	p.out.mu.Lock()
	out := string(bytes.ToValidUTF8(p.out.data, []byte("�")))
	truncated := p.out.truncated
	p.out.mu.Unlock()
	p.mu.Lock()
	stopped := p.stopped
	p.mu.Unlock()
	st := PreviewServiceStatus{Running: p.Running(), Command: p.command, Port: p.port, StartedAt: p.started, Stopped: stopped, Output: out, OutputTruncated: truncated}
	if !st.Running {
		code := 0
		if wait := p.sup.Wait(); wait != nil {
			code = -1
			var exit *exec.ExitError
			if errors.As(wait, &exit) {
				code = exit.ExitCode()
			}
		}
		st.ExitCode = &code
		st.Cleanup = "confirmed"
		if p.sup.CleanupError() != nil {
			st.Cleanup = "unknown"
		}
	}
	return st
}

// PreviewServices keeps at most one service per key (project or workspace).
type PreviewServices struct {
	mu       sync.Mutex
	services map[string]*PreviewProcess
}

// Start replaces an exited service; a running one must be stopped first.
func (s *PreviewServices) Start(key string, start func() (*PreviewProcess, error)) (PreviewServiceStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.services == nil {
		s.services = map[string]*PreviewProcess{}
	}
	if old := s.services[key]; old != nil && old.Running() {
		return old.Status(), ErrPreviewServiceRunning
	}
	if len(s.services) >= 64 {
		for k, p := range s.services {
			if !p.Running() {
				delete(s.services, k)
			}
		}
		if len(s.services) >= 64 {
			return PreviewServiceStatus{}, errors.New("preview service bound exceeded")
		}
	}
	p, err := start()
	if err != nil {
		return PreviewServiceStatus{}, err
	}
	s.services[key] = p
	return p.Status(), nil
}

// Stop stops the key's service (if any) and returns its final status.
func (s *PreviewServices) Stop(ctx context.Context, key string) (PreviewServiceStatus, error) {
	s.mu.Lock()
	p := s.services[key]
	s.mu.Unlock()
	if p == nil {
		return PreviewServiceStatus{}, nil
	}
	err := p.Stop(ctx)
	return p.Status(), err
}

// Status returns the key's last known service, or an empty status.
func (s *PreviewServices) Status(key string) PreviewServiceStatus {
	s.mu.Lock()
	p := s.services[key]
	s.mu.Unlock()
	if p == nil {
		return PreviewServiceStatus{}
	}
	return p.Status()
}

// StopAll stops every service, e.g. when the owner shuts down.
func (s *PreviewServices) StopAll(ctx context.Context) error {
	s.mu.Lock()
	all := make([]*PreviewProcess, 0, len(s.services))
	for _, p := range s.services {
		all = append(all, p)
	}
	s.mu.Unlock()
	var result error
	for _, p := range all {
		if p.Running() {
			result = errors.Join(result, p.Stop(ctx))
		}
	}
	return result
}

// PreviewService runs one service operation through the connected helper.
// Older helpers reject the request kind.
func (w *remoteWorkspace) PreviewService(ctx context.Context, op string, req PreviewServiceRequest) (PreviewServiceStatus, error) {
	if op != "start" && op != "stop" && op != "status" {
		return PreviewServiceStatus{}, errors.New("unknown preview service operation")
	}
	req.Workspace = w.ref
	var out PreviewServiceStatus
	e := w.c.peer.call(ctx, "", "service_"+op, req, &out)
	if e == nil {
		out.Shell = PreviewShell(w.ref.RemoteOS)
	}
	if e != nil && e.Error() == "helper request kind forbidden" {
		return out, ErrHelperOutdated
	}
	return out, e
}

// PreviewServiceController is implemented by remote workspaces whose helper
// can supervise a preview service.
type PreviewServiceController interface {
	PreviewService(ctx context.Context, op string, req PreviewServiceRequest) (PreviewServiceStatus, error)
}
