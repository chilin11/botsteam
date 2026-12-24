package api

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/process"
	"botsteam/internal/sshmcp"
)

// PrepareLocalACPRun has already checked the local binding and resolved its root.
func (s *Server) prepareACPHostShell(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID, root string) (string, func(), error) {
	broker := s.services.Permissions
	if runtime.GOOS != "darwin" || s.engine == nil || broker == nil || task.ReadOnly || !core.AllowsToolCapability(emp.ToolCapabilities, "shell") {
		return "", nil, nil
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", nil, nil
	}
	run := permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root, ToolCapabilities: emp.ToolCapabilities, AutoApprove: false}
	token, unregister := broker.Register(ctx, run)
	shell := hostShell{broker: broker, token: token, root: info, active: s.engine.ACPRunActive}
	socket, closeHost, err := sshmcp.HostShellHost(ctx, shell.call)
	if err != nil {
		unregister()
		return "", nil, err
	}
	return socket, func() { closeHost(); unregister() }, nil
}

type hostShell struct {
	broker *permissions.Broker
	token  string
	root   os.FileInfo
	active func(string, string) bool
}

var errHostShellDir = errors.New("HostShell cwd must be an existing, unprotected directory inside this project")

func (h hostShell) resolve(cwd string) (permissions.Run, string, os.FileInfo, error) {
	run, err := h.broker.Lookup(h.token)
	if err != nil || run.AutoApprove || !run.AllowsTool("bash") || !h.active(run.TaskID, run.RunID) {
		return run, "", nil, errors.New("HostShell disabled or Run no longer active; do not retry")
	}
	root, err := os.Stat(run.Root)
	if err != nil || !os.SameFile(root, h.root) || blockedPath(cwd) || strings.ContainsAny(cwd, "\r\n\x00") {
		return run, "", nil, errHostShellDir
	}
	if !filepath.IsAbs(cwd) {
		if cwd != "" && !filepath.IsLocal(cwd) {
			return run, "", nil, errHostShellDir
		}
		cwd = filepath.Join(run.Root, cwd)
	}
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return run, "", nil, errHostShellDir
	}
	rel, err := filepath.Rel(run.Root, dir)
	if err != nil || !filepath.IsLocal(rel) || blockedPath(rel) || strings.ContainsAny(dir, "\r\n") {
		return run, "", nil, errHostShellDir
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return run, "", nil, errHostShellDir
	}
	return run, dir, st, nil
}

func (h hostShell) call(ctx context.Context, in sshmcp.HostShellInput) (sshmcp.HostShellResult, error) {
	var result sshmcp.HostShellResult
	run, dir, st, err := h.resolve(in.CWD)
	if err != nil {
		return result, err
	}
	reason := "HostShell: run outside account isolation with your macOS permissions. Working directory: " + dir
	// Never execute an approval whose command or directory was shortened or redacted.
	if permissions.SafeText(in.Command, 4096) != in.Command || permissions.RedactAuditText(reason) != reason || strings.IndexFunc(in.Command, func(r rune) bool {
		return unicode.Is(unicode.Bidi_Control, r) || unicode.IsControl(r) && r != '\n' && r != '\t'
	}) >= 0 {
		return result, errors.New("HostShell requires a fully displayable command and directory; omit secrets")
	}
	if err = h.broker.AskOnce(ctx, run, core.NewID("host_shell"), "shell", in.Command, reason); err != nil {
		return result, err
	}
	_, now, current, err := h.resolve(in.CWD)
	if err != nil {
		return result, err
	}
	if now != dir || !os.SameFile(st, current) {
		return result, errHostShellDir
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(in.TimeoutSeconds)*time.Second)
	defer cancel()
	// Verify the actual cwd after chdir, closing the last symlink-swap window.
	const launch = `test "$(/bin/pwd -P && printf .)" = "$1
." || { echo 'HostShell working directory changed' >&2; exit 125; }
exec /bin/zsh -lc "$2"`
	cmd := exec.Command("/bin/sh", "-c", launch, "HostShell", dir, in.Command)
	cmd.Dir = dir
	cmd.Env = []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "BOTSTEAM_") && !strings.HasPrefix(entry, "PWD=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "PWD="+dir)
	var output hostShellOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = time.Second
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	proc, err := process.Start(cmd)
	if err != nil {
		return result, err
	}
	select {
	case <-ctx.Done():
		proc.RequestStop()
		result.TimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
	case <-proc.Done():
	}
	err = proc.Wait()
	if cleanup := proc.CleanupError(); cleanup != nil {
		return result, cleanup
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return result, err
		}
		result.ExitCode = exit.ExitCode()
	}
	result.Output = strings.ToValidUTF8(output.buf.String(), "?")
	result.Truncated = output.truncated
	return result, nil
}

const hostShellOutputLimit = 128 << 10

type hostShellOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (o *hostShellOutput) Write(p []byte) (int, error) {
	n := len(p)
	if left := hostShellOutputLimit - o.buf.Len(); n > left {
		p = p[:left]
		o.truncated = true
	}
	o.buf.Write(p)
	return n, nil
}
