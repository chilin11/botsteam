package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"botsteam/internal/codeindex"
	"botsteam/internal/codequery"
	"botsteam/internal/permissions"
	"botsteam/internal/runlog"
	"botsteam/internal/search"
)

// helperServer is tools-only: the agent, its model requests and Provider
// credentials stay in the local App. It never launches a remote Pi.
type helperServer struct {
	waits         chan struct{}
	logs          *runlog.Manager
	mu            sync.Mutex
	path, private string
	instance      string
	epoch         uint64
	peer          *peer
	ready         bool
	workspaces    map[string]*FileWorkspace
	toolRuns      map[string]*helperToolRun
	heartbeat     time.Time
	sudoPath      string          // test fixture override; never accepted from a protocol request
	services      PreviewServices // user-started preview services; die with this connection
	codeIndex     codeindex.Index
	codeQueryPool *codequery.Pool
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
	h := hello{Capabilities: []string{runFile, readLines, shellWait, shellLog, readBatchV1, codeContextV1, testImpactV1, gitInspectV1, applyPatchV1}, Nonce: opts.Nonce, OS: runtime.GOOS, Arch: runtime.GOARCH, NativePath: canonical, UserID: fmt.Sprint(os.Geteuid()), Protocol: ProtocolMajor}
	raw, _ := marshal(h)
	if e = writeFrame(opts.Stdout, frame{V: ProtocolMajor, Epoch: first.Epoch, ID: first.ID, Kind: "hello", Reply: true, Body: raw}); e != nil {
		return e
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &helperServer{path: canonical, private: private, instance: randomID(), epoch: first.Epoch, workspaces: map[string]*FileWorkspace{}, heartbeat: time.Now(), codeQueryPool: codequery.NewPool(4, 120*time.Second)}
	peerReady := make(chan struct{})
	s.peer = newPeer(life, opts.Stdin, opts.Stdout, first.Epoch, cancel, func(ctx context.Context, f frame) (json.RawMessage, error) { <-peerReady; return s.handle(ctx, f) })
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
	tools := make([]*helperToolRun, 0, len(s.toolRuns))
	for _, r := range s.toolRuns {
		tools = append(tools, r)
	}
	s.mu.Unlock()
	var result error
	for _, r := range tools {
		stop, done := context.WithTimeout(context.Background(), 4*time.Second)
		_, e := r.stop(stop)
		done()
		result = errors.Join(result, e)
	}
	s.mu.Lock()
	logs := s.logs
	s.mu.Unlock()
	if logs != nil {
		result = errors.Join(result, logs.Close())
	}
	if s.codeQueryPool != nil {
		s.codeQueryPool.Close()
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
	w := s.workspaces[resolvedWorkspaceKey(ref)]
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
	s.mu.Unlock()
	if !ready {
		return nil, errors.New("helper installation not ready")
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
	case queryStart, queryPoll, queryCancel:
		return s.handleCodeQuery(ctx, f)
	case readBatchV1, codeContextV1, testImpactV1, gitInspectV1, applyPatchV1:
		return s.handleEfficiencyTool(ctx, f)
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
	case shellLog:
		return s.handleShellLog(ctx, f)
	case "shell_start", "shell_poll", shellWait, "shell_cancel", "tools_stop":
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
		if f.Kind == shellWait {
			select {
			case s.waits <- struct{}{}:
				defer func() { <-s.waits }()
			default:
				return marshal(ShellResult{Busy: true})
			}
			out, err := r.waitShell(ctx, req)
			if err != nil {
				return nil, err
			}
			return marshal(out)
		}
		if f.Kind == "shell_poll" {
			out, err := r.shellResult(req.CallID)
			if err != nil {
				return nil, err
			}
			return marshal(out)
		}
		if f.Kind == "shell_cancel" {
			bounded, done := context.WithTimeout(ctx, 6*time.Second)
			defer done()
			out, err := r.cancelShell(bounded, req.CallID)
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
	case relinkResolveKind:
		return s.handleRelinkResolve(f)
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
		old := s.workspaces[resolvedWorkspaceKey(w.ref)]
		if old != nil {
			w.Close()
			w = old
		} else if len(s.workspaces) >= 128 {
			s.mu.Unlock()
			w.Close()
			return nil, errors.New("workspace bound exceeded")
		} else {
			s.workspaces[resolvedWorkspaceKey(w.ref)] = w
		}
		s.mu.Unlock()
		return marshal(w.Ref())
	case runFile, readLines, "list", "read", "read_chunk", "write_chunk", "apply", "diff", "rules", "git_head", grepNoFollow, findNoFollow, grepCredentialSafe, findCredentialSafe, listCredentialSafe, "credential_check_v1":
		var req fileRequest
		if f.Kind == readLines {
			req.Offset, req.Limit = 1, 2000
		}
		modern := f.Kind == runFile || f.Kind == readLines
		decodeFile := decode
		if modern {
			decodeFile = decodeToolRequest
		}
		if e := decodeFile(f.Body, &req); e != nil {
			return nil, e
		}
		if modern && (f.Run == "" || req.RunNonce == "") {
			return nil, ErrOffline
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
			if modern {
				if run.request.RunNonce != req.RunNonce || run.request.Workspace != req.Workspace || f.Epoch != s.epoch {
					return nil, ErrOffline
				}
				if err := run.verifyRoot(); err != nil {
					return nil, err
				}
				if f.Kind == runFile {
					switch req.Operation {
					case "read", "apply", "diff", "rules", "credential_check_v1", listCredentialSafe, grepCredentialSafe, findCredentialSafe, "read_chunk":
						f.Kind = req.Operation
					default:
						return nil, ErrUnsupported
					}
				}
			}
			// Stop waits for all admitted file operations before writing its proof.
		}
		w, e := s.workspace(req.Workspace)
		if e != nil {
			return nil, e
		}
		if modern && f.Kind != "credential_check_v1" && permissions.ClassifyPath(req.Path) == permissions.PathApprovalOnce && req.Target == "" {
			return nil, ErrPermission
		}
		if modern && req.Target != "" {
			stamp, err := w.targetStamp(req.Path, true)
			if err != nil || stamp != req.Target {
				return nil, ErrConflict
			}
		}
		var result any
		switch f.Kind {
		case readLines:
			if !validRange(req.Offset, req.Limit) {
				return nil, errLineRange
			}
			var file FileSnapshot
			file, e = w.Read(ctx, req.Path)
			if e == nil {
				result = sliceLines(file, int(req.Offset), req.Limit)
			}
		case "list":
			result, e = w.List(ctx, req.Path)
		case listCredentialSafe:
			result, e = w.list(ctx, req.Path, true)
		case "credential_check_v1":
			if modern {
				var stamp string
				stamp, e = w.targetStamp(req.Path, req.Expected == "create")
				result = stamp
			} else {
				result, e = struct{}{}, w.CheckCredentialPath(ctx, req.Path, req.Expected == "create")
			}
		case "read":
			result, e = w.Read(ctx, req.Path)
		case "read_chunk":
			result, e = w.ReadChunk(ctx, req.Path, req.Offset, req.Length)
		case "write_chunk":
			if req.Upload == nil {
				return nil, errors.New("upload fields required")
			}
			u := req.Upload
			result, e = struct{}{}, w.WriteChunk(ctx, UploadChunk{Path: req.Path, Token: u.Token, Offset: req.Offset, Data: u.Data, Total: u.Total, SHA256: u.SHA256, Abort: u.Abort})
		case "apply":
			result, e = w.Apply(ctx, req.Path, req.Expected, req.Content)
		case "diff":
			result, e = w.Diff(ctx, req.Path, req.Content)
		case "rules":
			result, e = w.Rules(ctx)
		case "git_head":
			result, e = w.GitHead(ctx, req.Path, s.private)
		case grepNoFollow, findNoFollow, grepCredentialSafe, findCredentialSafe:
			if req.Search == nil {
				return nil, fmt.Errorf("%w: search arguments required", search.ErrInvalid)
			}
			tool := "grep"
			if f.Kind == findNoFollow || f.Kind == findCredentialSafe {
				tool = "find"
			}
			result, e = w.Search(ctx, tool, *req.Search)
		}
		if e != nil {
			return nil, notFound(e)
		}
		return marshal(result)
	default:
		// Includes the removed remote-Pi kinds (start, stop, rpc_input) and the
		// pre-no-follow grep/find names.
		return nil, errors.New("helper request kind forbidden")
	}
}

// install accepts only the tools-only mode the client has always requested;
// a full remote Pi installation is no longer supported.
func (s *helperServer) install(_ context.Context, req installRequest) error {
	if !req.ToolsOnly {
		return fmt.Errorf("%w: remote Pi installation removed; only tools_only is supported", ErrUnsupported)
	}
	if len(req.ManifestHash) != 64 {
		return errors.New("invalid tool helper manifest")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ready {
		return errors.New("helper install already attempted")
	}
	s.ready = true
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
