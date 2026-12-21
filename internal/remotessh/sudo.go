package remotessh

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// sudoAuth sees only the stderr of an absolute, helper-launched sudo process.
// Its random markers are never supplied by the model or exposed in tool output.
// Passwords are sent only after sudo asks, never pre-fed into a command's stdin.
type sudoAuth struct {
	changed                           chan struct{}
	mu                                sync.Mutex
	pipe                              *os.File
	output                            *shellOutput
	prompt, success, cleanup, pending string
	prompts, sent                     int
	authenticated                     bool
	cleaned                           bool
	secrets                           []string
}

func newSudoCommand(executable, helper, command string, output *shellOutput) (*exec.Cmd, *sudoAuth, *os.File, error) {
	if executable == "" {
		executable = "/usr/bin/sudo"
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	nonce := randomID()
	a := &sudoAuth{changed: make(chan struct{}), pipe: w, output: output, prompt: "__BOTSTEAM_SUDO_" + randomID() + "__", success: "__BOTSTEAM_EXEC_" + nonce + "__", cleanup: "__BOTSTEAM_CLEAN_" + nonce + "__"}
	// -k with a command ignores and does not update sudo's timestamp cache.
	// The elevated helper owns the root command group and requires START after
	// authentication. Its lifetime pipe is never inherited by the root command.
	cmd := exec.Command(executable, "-k", "-S", "-p", a.prompt, "-u", "root", "-H", "--", helper, "sudo-exec", nonce, command)
	cmd.Stdin = r
	return cmd, a, r, nil
}
func (a *sudoAuth) Write(p []byte) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := len(p)
	a.pending += string(p)
	for len(a.pending) > 0 {
		markers := []string{a.cleanup}
		if !a.authenticated {
			markers = append(markers, a.prompt, a.success)
		}
		index, found := -1, ""
		for _, marker := range markers {
			if i := strings.Index(a.pending, marker); i >= 0 && (index < 0 || i < index) {
				index, found = i, marker
			}
		}
		if index >= 0 {
			_, _ = a.output.Write([]byte(a.pending[:index]))
			a.pending = a.pending[index+len(found):]
			if a.changed != nil {
				close(a.changed)
				a.changed = make(chan struct{})
			}
			switch found {
			case a.prompt:
				a.prompts++
			case a.success:
				a.authenticated = true
				_, _ = a.pipe.Write([]byte("START\n"))
			case a.cleanup:
				if a.authenticated {
					a.cleaned = true
				}
			}
			continue
		}
		keep := 0
		for _, marker := range markers {
			for k := 1; k < len(marker) && k <= len(a.pending); k++ {
				if strings.HasSuffix(a.pending, marker[:k]) && k > keep {
					keep = k
				}
			}
		}
		if len(a.pending) > keep {
			_, _ = a.output.Write([]byte(a.pending[:len(a.pending)-keep]))
			a.pending = a.pending[len(a.pending)-keep:]
		}
		break
	}
	return n, nil
}
func (a *sudoAuth) state() (int, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.prompts, a.authenticated
}
func (a *sudoAuth) send(attempt int, secret []byte) error {
	if len(secret) == 0 || len(secret) > 1024 || strings.ContainsAny(string(secret), "\x00\r\n") {
		return errors.New("invalid bounded sudo credential")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.authenticated || attempt != a.prompts || attempt != a.sent+1 || attempt > 2 {
		return errors.New("sudo credential request expired or reused")
	}
	a.sent = attempt
	a.secrets = append(a.secrets, string(secret))
	value := append(append([]byte(nil), secret...), '\n')
	defer clear(value)
	if _, err := a.pipe.Write(value); err != nil {
		return errors.New("sudo credential input closed")
	}
	return nil
}
func (a *sudoAuth) close() { a.mu.Lock(); defer a.mu.Unlock(); _ = a.pipe.Close() }
func (a *sudoAuth) finish() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, _ = a.output.Write([]byte(a.pending))
	a.pending = ""
	secrets := a.secrets
	a.secrets = nil
	return secrets
}

type shellSecretRequest struct {
	Nonce   string `json:"nonce"`
	CallID  string `json:"call_id"`
	Attempt int    `json:"attempt"`
	Secret  []byte `json:"secret"`
}

func (r *helperToolRun) shellSecret(req shellSecretRequest) error {
	defer clear(req.Secret)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil || req.Nonce != r.request.RunNonce {
		return ErrOffline
	}
	j := r.jobs[req.CallID]
	if j == nil || j.auth == nil {
		return errors.New("no active sudo credential request")
	}
	select {
	case <-j.done:
		return errors.New("sudo process already settled")
	default:
	}
	return j.auth.send(req.Attempt, req.Secret)
}

// Sudo uses the same immutable ToolRun and execution fence as ordinary Shell.
// No command is restarted if a secret acknowledgement, connection or poll is lost.
func (r *ToolRun) Sudo(ctx context.Context, callID, command string, timeout int, secret func(context.Context, bool) (string, error)) (ShellResult, error) {
	return r.shell(ctx, callID, command, timeout, true, secret)
}
