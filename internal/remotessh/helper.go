package remotessh

import (
	"bufio"
	"bytes"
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
	"botsteam/internal/search"
)

type helperServer struct {
	mu                sync.Mutex
	path, private, pi string
	instance          string
	epoch             uint64
	peer              *peer
	ready             bool
	installing        bool
	toolsOnly         bool
	workspaces        map[string]*FileWorkspace
	runs              map[string]*helperRun
	toolRuns          map[string]*helperToolRun
	heartbeat         time.Time
	sudoPath          string          // test fixture override; never accepted from a protocol request
	services          PreviewServices // user-started preview services; die with this connection
}

// ServeHelper serves exactly one bounded SSH stdio connection. No daemon,
// provider loop, DB, local control-plane token, shell command API or scheduler.
func ServeHelper(ctx context.Context, opts HelperOptions) error {
	if len(opts.Nonce) != 48 || opts.Stdin == nil || opts.Stdout == nil {
		return errors.New("invalid helper launch")
	}
	canonical, e := filepath.EvalSymlinks(opts.NativePath)
	if e != nil {
		return e
	}
	if canonical != opts.NativePath {
		return errors.New("helper install path must be canonical")
	}
	if e = checkPrivate(canonical, true); e != nil {
		return e
	}
	private := filepath.Dir(canonical)
	if e = checkPrivate(private, true); e != nil {
		return e
	}
	if home, err := os.UserHomeDir(); err == nil {
		if err = validateRuntimeHome(private, home); err != nil {
			return err
		}
	}
	if e = exchangeMagic(opts.Stdin, opts.Stdout, false); e != nil {
		return e
	}
	first, e := readFrame(opts.Stdin)
	if e != nil {
		return e
	}
	var body struct {
		Nonce string `json:"nonce"`
	}
	if e = decode(first.Body, &body); e != nil {
		return e
	}
	if first.Kind != "hello" || first.Reply || first.Epoch == 0 || body.Nonce != opts.Nonce {
		return errors.New("helper hello nonce mismatch")
	}
	h := hello{Nonce: opts.Nonce, OS: runtime.GOOS, Arch: runtime.GOARCH, NativePath: canonical, UserID: fmt.Sprint(os.Geteuid()), Protocol: ProtocolMajor}
	raw, _ := marshal(h)
	if e = writeFrame(opts.Stdout, frame{V: ProtocolMajor, Epoch: first.Epoch, ID: first.ID, Kind: "hello", Reply: true, Body: raw}); e != nil {
		return e
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &helperServer{path: canonical, private: private, instance: randomID(), epoch: first.Epoch, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}, heartbeat: time.Now()}
	peerReady := make(chan struct{})
	s.peer = newPeer(life, opts.Stdin, opts.Stdout, first.Epoch, cancel, func(ctx context.Context, f frame) (json.RawMessage, error) { <-peerReady; return s.handle(ctx, f) }, nil)
	close(peerReady) // publish s.peer before any handler can use its lifetime
	// Missing heartbeats stop admission and all supervised processes; a receipt
	// is persisted only AFTER actual wait/event drain and private cleanup.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.peer.fail(ctx.Err())
		case <-s.peer.done:
			goto cleanup
		case <-ticker.C:
			if !s.peer.responsiveWithin(20 * time.Second) {
				s.peer.fail(errors.New("helper heartbeat timeout"))
			}
		}
	}
cleanup:
	s.mu.Lock()
	s.ready = false
	runs := make([]*helperRun, 0, len(s.runs))
	for _, r := range s.runs {
		runs = append(runs, r)
	}
	s.mu.Unlock()
	s.mu.Lock()
	tools := make([]*helperToolRun, 0, len(s.toolRuns))
	for _, r := range s.toolRuns {
		tools = append(tools, r)
	}
	s.mu.Unlock()
	var result error
	for _, r := range runs {
		stop, done := context.WithTimeout(context.Background(), 4*time.Second)
		_, e := r.stop(stop)
		done()
		result = errors.Join(result, e)
	}
	for _, r := range tools {
		stop, done := context.WithTimeout(context.Background(), 4*time.Second)
		_, e := r.stop(stop)
		done()
		result = errors.Join(result, e)
	}
	// Preview services are user-started, not task Runs: stop them with the
	// connection. Their outcome does not gate task cleanup receipts.
	services, servicesDone := context.WithTimeout(context.Background(), 4*time.Second)
	_ = s.services.StopAll(services)
	servicesDone()
	s.mu.Lock()
	for _, w := range s.workspaces {
		w.Close()
	}
	s.mu.Unlock()
	return result
}
func (s *helperServer) workspace(ref WorkspaceRef) (*FileWorkspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.workspaces[ref.RootIdentity]
	if w == nil || ref.Kind != "ssh" || ref.CanonicalRoot != w.ref.CanonicalRoot || ref.RemoteOS != runtime.GOOS {
		return nil, errors.New("workspace must be resolved with matching native root identity")
	}
	return w, nil
}
func (s *helperServer) handle(ctx context.Context, f frame) (json.RawMessage, error) {
	if f.Kind == "heartbeat" {
		s.mu.Lock()
		s.heartbeat = time.Now()
		s.mu.Unlock()
		return marshal(struct{}{})
	}
	if f.Kind == "install" {
		var req installRequest
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		return nil, s.install(ctx, req)
	}
	if f.Kind == "receipt" {
		var req struct {
			Handle string `json:"handle"`
			Nonce  string `json:"nonce"`
			Epoch  uint64 `json:"epoch"`
		}
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		r, e := s.readReceipt(req.Handle, req.Nonce, req.Epoch)
		if e != nil {
			return nil, e
		}
		return marshal(r)
	}
	s.mu.Lock()
	ready := s.ready
	toolsOnly := s.toolsOnly
	s.mu.Unlock()
	if !ready {
		return nil, errors.New("helper/Pi installation not ready")
	}
	switch f.Kind {
	case "tools_begin":
		var req ToolRunRequest
		if err := decodeToolRequest(f.Body, &req); err != nil {
			return nil, err
		}
		if req.RunHandle != f.Run {
			return nil, ErrNotStarted
		}
		r, err := s.beginTools(req)
		if err != nil {
			return nil, err
		}
		return marshal(r.ack)
	case "shell_secret":
		defer clear(f.Body)
		var req shellSecretRequest
		if err := decodeToolRequest(f.Body, &req); err != nil {
			return nil, errors.New("invalid sudo credential envelope")
		}
		s.mu.Lock()
		r := s.toolRuns[f.Run]
		s.mu.Unlock()
		if r == nil {
			clear(req.Secret)
			return nil, ErrOffline
		}
		return nil, r.shellSecret(req)
	case "shell_start", "shell_poll", "tools_stop":
		var req ShellRequest
		if err := decodeToolRequest(f.Body, &req); err != nil {
			return nil, err
		}
		s.mu.Lock()
		r := s.toolRuns[f.Run]
		s.mu.Unlock()
		if r == nil && f.Kind == "tools_stop" {
			out, err := s.readReceipt(f.Run, req.Nonce, s.epoch)
			if err != nil || out.Cleanup != "confirmed" {
				return nil, ErrCleanupUnknown
			}
			return marshal(out)
		}
		if r == nil || req.Nonce != r.request.RunNonce {
			return nil, ErrCleanupUnknown
		}
		if f.Kind == "shell_start" {
			return nil, r.startShell(req)
		}
		if f.Kind == "shell_poll" {
			out, err := r.shellResult(req.CallID)
			if err != nil {
				return nil, err
			}
			return marshal(out)
		}
		out, err := r.stop(ctx)
		if err != nil {
			return nil, err
		}
		return marshal(out)
	case "ports":
		ports, err := listListeningPorts()
		if err != nil {
			return nil, err
		}
		return marshal(ports)
	case "service_start", "service_stop", "service_status":
		return s.previewService(ctx, f.Kind, f.Body)
	case "browse":
		var req struct {
			Path string `json:"path"`
		}
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		return browse(req.Path)
	case "mkdir":
		var req struct {
			Path string `json:"path"`
			Name string `json:"name"`
		}
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		return makeDirectory(req.Path, req.Name, s.private)
	case "resolve":
		var req struct {
			Path string `json:"path"`
		}
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		w, e := OpenFileWorkspace(req.Path, s.private)
		if e != nil {
			return nil, e
		}
		s.mu.Lock()
		old := s.workspaces[w.ref.RootIdentity]
		if old != nil {
			w.Close()
			w = old
		} else if len(s.workspaces) >= 128 {
			s.mu.Unlock()
			w.Close()
			return nil, errors.New("workspace bound exceeded")
		} else {
			s.workspaces[w.ref.RootIdentity] = w
		}
		s.mu.Unlock()
		return marshal(w.Ref())
	case "list", "read", "read_chunk", "apply", "diff", "rules", "git_head", "grep", "find":
		var req fileRequest
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		if f.Run != "" {
			s.mu.Lock()
			run := s.toolRuns[f.Run]
			s.mu.Unlock()
			if run == nil {
				return nil, ErrOffline
			}
			run.mu.Lock()
			defer run.mu.Unlock()
			if run.closed || run.ctx.Err() != nil || run.request.Workspace.RootIdentity != req.Workspace.RootIdentity || run.request.Workspace.CanonicalRoot != req.Workspace.CanonicalRoot {
				return nil, ErrOffline
			}
			// Stop waits for all admitted file operations before writing its proof.
		}
		w, e := s.workspace(req.Workspace)
		if e != nil {
			return nil, e
		}
		var result any
		switch f.Kind {
		case "list":
			result, e = w.List(ctx, req.Path)
		case "read":
			result, e = w.Read(ctx, req.Path)
		case "read_chunk":
			result, e = w.ReadChunk(ctx, req.Path, req.Offset, req.Length)
		case "apply":
			result, e = w.Apply(ctx, req.Path, req.Expected, req.Content)
		case "diff":
			result, e = w.Diff(ctx, req.Path, req.Content)
		case "rules":
			result, e = w.Rules(ctx)
		case "git_head":
			result, e = w.GitHead(ctx, req.Path, s.private)
		case "grep", "find":
			if req.Search == nil {
				return nil, fmt.Errorf("%w: search arguments required", search.ErrInvalid)
			}
			result, e = w.Search(ctx, f.Kind, *req.Search)
		}
		if e != nil {
			return nil, notFound(e)
		}
		return marshal(result)
	case "start":
		if toolsOnly {
			return nil, errors.New("remote Pi execution disabled; Provider credentials must stay local")
		}
		var req StartRequest
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		if req.RunHandle != f.Run {
			return nil, errors.New("Run handle mismatch")
		}
		r, e := s.start(ctx, req)
		if e != nil {
			return nil, e
		}
		return marshal(r.ack)
	case "stop":
		var req struct {
			Nonce string `json:"nonce"`
		}
		if e := decode(f.Body, &req); e != nil {
			return nil, e
		}
		s.mu.Lock()
		r := s.runs[f.Run]
		s.mu.Unlock()
		if r == nil || r.request.RunNonce != req.Nonce {
			return nil, ErrCleanupUnknown
		}
		receipt, e := r.stop(ctx)
		if e != nil {
			return nil, e
		}
		return marshal(receipt)
	case "rpc_input":
		s.mu.Lock()
		r := s.runs[f.Run]
		s.mu.Unlock()
		if r == nil {
			return nil, errors.New("unknown Run")
		}
		return nil, r.writeRPC(ctx, f.Body)
	default:
		return nil, errors.New("helper request kind forbidden")
	}
}
func (s *helperServer) install(ctx context.Context, req installRequest) error {
	if req.ToolsOnly {
		if len(req.ManifestHash) != 64 {
			return errors.New("invalid tool helper manifest")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ready || s.installing {
			return errors.New("helper install already attempted")
		}
		s.ready = true
		s.toolsOnly = true
		return nil
	}
	want, e := piAsset(runtime.GOOS + "/" + runtime.GOARCH)
	if e != nil {
		return e
	}
	if req.Asset != want || len(req.ManifestHash) != 64 {
		return errors.New("official pinned manifest mismatch")
	}
	s.mu.Lock()
	if s.ready || s.installing {
		s.mu.Unlock()
		return errors.New("helper install already attempted")
	}
	s.installing = true
	s.mu.Unlock()
	archive := filepath.Join(s.path, want.Name)
	if e = verifyLocal(archive, want.SHA256, want.Bytes); e != nil {
		return e
	}
	destination := filepath.Join(s.path, "official-pi")
	// Always re-extract from the just-verified archive; never trust a prior tree.
	if st, statErr := os.Lstat(destination); statErr == nil {
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("unexpected official Pi destination type")
		}
		if e = os.RemoveAll(destination); e != nil {
			return e
		}
	}
	if e = ExtractArchive(archive, want.Format, destination); e != nil {
		return e
	}
	pi, e := findPi(destination, runtime.GOOS, runtime.GOARCH)
	if e != nil {
		return e
	}
	probeDir, e := os.MkdirTemp(s.path, "probe-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(probeDir)
	// Version and RPC probes have a private HOME/agent directory and no provider
	// secrets. They send only get_state/get_session_stats/abort, NEVER a prompt.
	var version limitBuffer
	cmd := exec.Command(pi, "--version")
	cmd.Dir = probeDir
	cmd.Env = isolatedEnv(probeDir, nil)
	cmd.Stdout = &version
	cmd.Stderr = io.Discard
	supervisor, e := process.Start(cmd)
	if e != nil {
		return e
	}
	stop := context.AfterFunc(ctx, func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		supervisor.Stop(c)
	})
	e = supervisor.Wait()
	stop()
	if e != nil {
		return errors.New("official Pi version probe failed")
	}
	if supervisor.CleanupError() != nil {
		return ErrCleanupUnknown
	}
	if version.overflow || !bytes.Contains(version.b, []byte(PiVersion)) {
		return errors.New("official Pi version mismatch")
	}
	if e = probeRPC(ctx, pi, probeDir); e != nil {
		return e
	}
	marker, _ := json.Marshal(struct {
		Manifest string `json:"manifest"`
		Pi       string `json:"pi"`
		Protocol int    `json:"protocol"`
	}{req.ManifestHash, PiVersion, ProtocolMajor})
	if e = atomicPrivateWrite(filepath.Join(s.path, "ready.json"), marker); e != nil {
		return e
	}
	s.mu.Lock()
	s.pi = pi
	s.ready = true
	s.mu.Unlock()
	return nil
}

type limitBuffer struct {
	b        []byte
	overflow bool
}

func (b *limitBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.b)+n > 64*1024 {
		b.overflow = true
		p = p[:max(0, 64*1024-len(b.b))]
	}
	b.b = append(b.b, p...)
	return n, nil
}
func piArgs(system, extension string) []string {
	args := []string{"--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files", "--no-approve", "--system-prompt", system, "--append-system-prompt", ""}
	if extension != "" {
		args = append(args, "-e", extension)
	}
	return args
}
func probeRPC(ctx context.Context, pi, dir string) error {
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.Command(pi, piArgs("Protocol probe; no model requests.", "")...)
	cmd.Dir = dir
	cmd.Env = isolatedEnv(dir, nil)
	cmd.Stderr = io.Discard
	in, e := cmd.StdinPipe()
	if e != nil {
		return e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		return e
	}
	sup, e := process.Start(cmd)
	if e != nil {
		return e
	}
	defer func() {
		in.Close()
		out.Close()
		c, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		sup.Stop(c)
	}()
	stop := context.AfterFunc(probe, func() { in.Close(); out.Close() })
	defer stop()
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 4096), maxFrameBytes/2)
	for _, kind := range []string{"get_state", "get_session_stats", "abort"} {
		id := randomID()
		command, _ := json.Marshal(map[string]string{"id": id, "type": kind})
		if _, e = in.Write(append(command, '\n')); e != nil {
			return errors.New("Pi RPC probe write failed")
		}
		found := false
		for scanner.Scan() {
			var rec struct {
				ID      string `json:"id"`
				Type    string `json:"type"`
				Success bool   `json:"success"`
			}
			if json.Unmarshal(scanner.Bytes(), &rec) != nil {
				return errors.New("Pi RPC probe invalid output")
			}
			if rec.ID == id && rec.Type == "response" {
				if !rec.Success {
					return errors.New("Pi RPC probe command rejected")
				}
				found = true
				break
			}
		}
		if !found {
			return errors.New("Pi RPC probe incomplete/unsupported")
		}
	}
	in.Close()
	out.Close()
	cleanup, cancelCleanup := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelCleanup()
	if e = sup.Stop(cleanup); e != nil {
		return e
	}
	return nil
}

// makeDirectory creates ONE new folder in an existing directory for the
// workspace picker (the local system picker's "New Folder"), then browses it.
// The name is a single component; never an existing entry, link or the
// helper's private directory.
func makeDirectory(parent, name, private string) (json.RawMessage, error) {
	if name == "" || name == "." || name == ".." || len(name) > 255 || strings.ContainsAny(name, "/\\\x00\r\n") {
		return nil, errors.New("folder name must be one path component")
	}
	if !filepath.IsAbs(parent) || strings.HasPrefix(parent, `\\`) || strings.HasPrefix(parent, "//") || len(parent) > 4096 {
		return nil, ErrEscape
	}
	canonical, e := filepath.EvalSymlinks(parent)
	if e != nil {
		return nil, notFound(e)
	}
	if st, e := os.Lstat(canonical); e != nil || !st.IsDir() {
		return nil, errors.New("directory required")
	}
	target := filepath.Join(canonical, name)
	if private != "" && overlaps(target, private) {
		return nil, ErrEscape
	}
	if e = os.Mkdir(target, 0o755); e != nil {
		if os.IsExist(e) {
			return nil, errors.New("a file or folder with that name already exists")
		}
		if os.IsPermission(e) {
			return nil, fmt.Errorf("%w: cannot create a folder in %s", ErrPermission, canonical)
		}
		return nil, e
	}
	return browse(target)
}

func browse(absolute string) (json.RawMessage, error) {
	// The helper inherits the SSH account's environment, not Pi's private HOME.
	// Empty picker requests start at the real login home, never the filesystem root.
	if absolute == "" {
		var err error
		absolute, err = os.UserHomeDir()
		if err != nil {
			return nil, errors.New("SSH account home directory unavailable")
		}
	}
	if !filepath.IsAbs(absolute) || strings.HasPrefix(absolute, `\\`) || strings.HasPrefix(absolute, "//") || len(absolute) > 4096 {
		return nil, ErrEscape
	}
	canonical, e := filepath.EvalSymlinks(absolute)
	if e != nil {
		return nil, notFound(e)
	}
	st, e := os.Lstat(canonical)
	if e != nil || !st.IsDir() {
		return nil, errors.New("directory required")
	}
	entries, e := os.ReadDir(canonical)
	if os.IsPermission(e) {
		return nil, fmt.Errorf("%w: cannot list %s", ErrPermission, canonical)
	}
	if e != nil {
		return nil, e
	}
	out := BrowseResult{Path: canonical, Entries: []string{}}
	if parent := filepath.Dir(canonical); parent != canonical {
		out.Parent = parent
	}
	for _, entry := range entries {
		if len(out.Entries) >= 2000 {
			break
		}
		if entry.Type().IsDir() && entry.Type()&os.ModeSymlink == 0 {
			out.Entries = append(out.Entries, entry.Name())
		}
	}
	return marshal(out)
}
