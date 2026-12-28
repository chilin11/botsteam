package codequery

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"botsteam/internal/codeindex"
	"botsteam/internal/process"
)

// PoolScope partitions pooled language servers by execution authority, workspace
// identity and effective permission scope. Servers are never shared across scopes.
type PoolScope struct {
	ProjectID           string
	CanonicalRoot       string
	FSIdentity          string
	ExecutionGeneration string
	AuthorityEpoch      string
	PermissionScope     string
}

type poolKey struct {
	scope      PoolScope
	backend    string
	executable string
	envHash    string
	configHash string
}

type pooledServer struct {
	key       poolKey
	root      string
	tmpDir    string
	sup       *process.Supervisor
	in        io.WriteCloser
	out       io.ReadCloser
	reader    *bufio.Reader
	enc       *json.Encoder
	nextID    int
	lastUsed  time.Time
	idleTimer *time.Timer

	callMu sync.Mutex
	served bool
	closed atomic.Bool
}

// Pool manages reusable MCP code-query servers with strict scope isolation,
// idle eviction, bounded concurrency and supervised process-tree teardown.
type Pool struct {
	mu           sync.Mutex
	entries      map[poolKey]*pooledServer
	maxInstances int
	idleTTL      time.Duration
	closed       bool
}

const (
	defaultPoolMaxInstances = 4
	defaultPoolIdleTTL      = 120 * time.Second
)

func NewPool(maxInstances int, idleTTL time.Duration) *Pool {
	if maxInstances <= 0 {
		maxInstances = defaultPoolMaxInstances
	}
	if idleTTL <= 0 {
		idleTTL = defaultPoolIdleTTL
	}
	return &Pool{
		entries:      make(map[poolKey]*pooledServer),
		maxInstances: maxInstances,
		idleTTL:      idleTTL,
	}
}

// RunBuiltinSymbol executes read_symbol purely via the in-process AST/syntax
// index without spawning external language servers or requiring mcp_execute.
func RunBuiltinSymbol(ctx context.Context, idx *codeindex.Index, ws codeindex.Workspace, raw json.RawMessage) (Result, error) {
	if len(raw) > maxInput {
		return Result{}, errors.New("code query arguments exceed 16 KiB")
	}
	var req codeindex.SymbolRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF || len(req.Symbols) == 0 || len(req.Symbols) > codeindex.MaxSymbolNames || req.MaxAnswerChars < 0 || req.MaxAnswerChars > codeindex.MaxSymbolChars {
		return Result{}, errors.New(`invalid read_symbol arguments: use args={"symbols":["name"]}; optional fields only: file, include_callers, include_callees, max_answer_chars`)
	}
	if idx == nil {
		idx = &codeindex.Index{}
	}
	resp, err := idx.ReadSymbols(ctx, ws, req)
	if err != nil {
		return Result{}, err
	}
	return Result{Symbols: resp.Symbols, Truncated: resp.Truncated}, nil
}

// Run executes an approved external code_query using a scope-isolated pooled server.
func (p *Pool) Run(ctx context.Context, scope PoolScope, root string, q Request) (Result, error) {
	if p == nil {
		return RunPrepared(ctx, root, q)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if root == "" {
		return Result{}, errors.New("project root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return Result{}, errors.New("invalid project root")
	}
	st, err := os.Lstat(abs)
	if err != nil || !st.IsDir() {
		return Result{}, errors.New("expected a project directory (not a symlink)")
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Result{}, errors.New("invalid project directory")
	}
	pl, err := prepare(realRoot, q)
	if err != nil {
		return Result{}, err
	}
	dirs := searchDirs(realRoot)
	return p.runPlan(ctx, scope, realRoot, q, pl, dirs)
}

func (p *Pool) runPlan(ctx context.Context, scope PoolScope, root string, q Request, pl plan, dirs []string) (Result, error) {
	callCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	exe, err := findExecutable(root, dirs, pl.name)
	if err != nil {
		return Result{}, err
	}
	env := childEnv(root, dirs)
	cfgHash := pl.name
	if pl.name == "ast-grep-server" {
		cli, err := findExecutable(root, dirs, "ast-grep")
		if err != nil {
			return Result{}, err
		}
		quoted := "'" + strings.ReplaceAll(cli, "'", `'\''`) + "'"
		if runtime.GOOS == "windows" {
			quoted = `"` + cli + `"`
		}
		env = append(env, "AST_GREP_PATH="+quoted)
		cfgHash += "|" + cli
	} else if pl.name == "serena" {
		cfgHash += "|" + strings.Join(pl.argv, "\x00")
	}
	scope.CanonicalRoot = root
	key := poolKey{
		scope:      scope,
		backend:    pl.name,
		executable: exe,
		envHash:    hashStrings(env),
		configHash: hashStrings([]string{cfgHash}),
	}
	srv, err := p.acquire(callCtx, key, root, exe, env, pl, dirs)
	if err != nil {
		return Result{}, err
	}
	calls := pl.calls
	if len(calls) == 0 {
		calls = []toolCall{{q.Operation, pl.args}}
	}
	res, err := srv.execute(callCtx, calls)
	if err != nil {
		// On cancellation, protocol error, timeout or crash: destroy immediately, never replay.
		p.evict(key, srv)
		return Result{}, err
	}
	p.touch(key, srv)
	return res, nil
}

func (p *Pool) acquire(ctx context.Context, key poolKey, root, exe string, env []string, pl plan, dirs []string) (*pooledServer, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("code query pool closed")
	}
	if existing := p.entries[key]; existing != nil && existing.alive() {
		if existing.idleTimer != nil {
			existing.idleTimer.Stop()
		}
		p.mu.Unlock()
		return existing, nil
	}
	// Evict dead entries or LRU idle entry when at capacity.
	for k, e := range p.entries {
		if !e.alive() {
			delete(p.entries, k)
			go e.shutdown()
		}
	}
	if len(p.entries) >= p.maxInstances {
		var oldestKey poolKey
		var oldest *pooledServer
		for k, e := range p.entries {
			if oldest == nil || e.lastUsed.Before(oldest.lastUsed) {
				oldestKey, oldest = k, e
			}
		}
		if oldest != nil {
			delete(p.entries, oldestKey)
			go oldest.shutdown()
		}
	}
	p.mu.Unlock()

	srv, err := startPooledServer(ctx, key, root, exe, env, pl, dirs)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		srv.shutdown()
		return nil, errors.New("code query pool closed")
	}
	if existing := p.entries[key]; existing != nil && existing.alive() {
		p.mu.Unlock()
		srv.shutdown()
		return existing, nil
	}
	srv.lastUsed = time.Now()
	p.entries[key] = srv
	p.mu.Unlock()
	return srv, nil
}

func (p *Pool) touch(key poolKey, srv *pooledServer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.entries[key] != srv {
		return
	}
	srv.lastUsed = time.Now()
	if srv.idleTimer != nil {
		srv.idleTimer.Stop()
	}
	ttl := p.idleTTL
	srv.idleTimer = time.AfterFunc(ttl, func() {
		p.evictIfIdle(key, srv, ttl)
	})
}

func (p *Pool) evictIfIdle(key poolKey, srv *pooledServer, ttl time.Duration) {
	p.mu.Lock()
	if p.entries[key] != srv || time.Since(srv.lastUsed) < ttl {
		p.mu.Unlock()
		return
	}
	delete(p.entries, key)
	p.mu.Unlock()
	srv.shutdown()
}

func (p *Pool) evict(key poolKey, srv *pooledServer) {
	p.mu.Lock()
	if p.entries[key] == srv {
		delete(p.entries, key)
	}
	p.mu.Unlock()
	srv.shutdown()
}

// Invalidate stops all pooled servers matching the predicate (or all if pred == nil).
func (p *Pool) Invalidate(pred func(PoolScope) bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	var victims []*pooledServer
	for k, srv := range p.entries {
		if pred == nil || pred(k.scope) {
			delete(p.entries, k)
			victims = append(victims, srv)
		}
	}
	p.mu.Unlock()
	for _, srv := range victims {
		srv.shutdown()
	}
}

// Close synchronously shuts down every pooled server and waits for process cleanup.
func (p *Pool) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	var victims []*pooledServer
	for k, srv := range p.entries {
		delete(p.entries, k)
		victims = append(victims, srv)
	}
	p.mu.Unlock()
	for _, srv := range victims {
		srv.shutdown()
	}
}

func startPooledServer(ctx context.Context, key poolKey, root, exe string, env []string, pl plan, dirs []string) (*pooledServer, error) {
	cwd := root
	tmpDir := ""
	if pl.name != "gopls" {
		tmp, err := os.MkdirTemp("", "botsteam-codequery-")
		if err != nil {
			return nil, errors.New("cannot create private tool directory")
		}
		realTmp, err := filepath.EvalSymlinks(tmp)
		if err != nil || within(root, realTmp) {
			_ = os.RemoveAll(tmp)
			return nil, errors.New("private tool directory must be outside project")
		}
		tmpDir = realTmp
		cwd = realTmp
		if pl.name == "serena" {
			metadata := filepath.Join(realTmp, "project")
			if serenaProject(root, realTmp, metadata, pl, dirs) != nil {
				_ = os.RemoveAll(tmpDir)
				return nil, errors.New("cannot prepare private Serena configuration")
			}
			env = append(env, "SERENA_HOME="+realTmp)
		}
	}

	cmd := exec.Command(exe, pl.argv...)
	cmd.Dir = cwd
	cmd.Env = env
	in, err := cmd.StdinPipe()
	if err != nil {
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
		return nil, errors.New("cannot open tool stdin")
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
		return nil, errors.New("cannot open tool stdout")
	}
	sup, err := process.Start(cmd)
	if err != nil {
		_ = in.Close()
		_ = out.Close()
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
		return nil, fmt.Errorf("cannot start installed %s; check its executable and dependencies", pl.name)
	}
	srv := &pooledServer{
		key:    key,
		root:   root,
		tmpDir: tmpDir,
		sup:    sup,
		in:     in,
		out:    out,
		reader: bufio.NewReaderSize(out, 4096),
		enc:    json.NewEncoder(in),
		nextID: 2,
	}
	if err := srv.initialize(ctx); err != nil {
		srv.shutdown()
		return nil, err
	}
	return srv, nil
}

func (s *pooledServer) alive() bool {
	return s != nil && !s.closed.Load() && s.sup != nil && s.sup.StillRunning()
}

func (s *pooledServer) shutdown() {
	if !s.closed.CompareAndSwap(false, true) {
		return
	}
	s.callMu.Lock()
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	_ = s.in.Close()
	_ = s.out.Close()
	if s.sup != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.sup.Stop(stopCtx)
		cancel()
	}
	if s.tmpDir != "" {
		_ = os.RemoveAll(s.tmpDir)
	}
	s.callMu.Unlock()
}

func (s *pooledServer) send(m args) error {
	m["jsonrpc"] = "2.0"
	if s.enc.Encode(m) != nil {
		return errors.New("code tool closed its input")
	}
	return nil
}

// readResponse enforces per-request 2 MiB and 256-frame limits on the persistent reader.
func (s *pooledServer) readResponse(id string) (json.RawMessage, error) {
	frames, wire := 0, 0
	for {
		line, err := readBoundedLine(s.reader, maxWire-wire)
		if err != nil {
			if errors.Is(err, errWire) {
				return nil, errWire
			}
			return nil, errors.New("code tool closed stdout or exceeded response limit; check server and language dependencies")
		}
		frames++
		wire += len(line)
		if frames > 256 || wire > maxWire {
			return nil, errWire
		}
		trimmed := strings.TrimSpace(string(line))
		if trimmed == "" {
			continue
		}
		var m struct {
			JSONRPC           string
			Method            string
			ID, Result, Error json.RawMessage
		}
		if json.Unmarshal([]byte(trimmed), &m) != nil || m.JSONRPC != "2.0" {
			return nil, errWire
		}
		if m.Method != "" {
			if len(m.ID) == 0 {
				continue
			}
			reply := args{"id": m.ID}
			switch m.Method {
			case "roots/list":
				reply["result"] = args{"roots": []args{{"uri": rootURI(s.root), "name": "project"}}}
			case "ping":
				reply["result"] = args{}
			default:
				reply["error"] = args{"code": -32601, "message": "Method not found"}
			}
			if err := s.send(reply); err != nil {
				return nil, err
			}
			continue
		}
		if string(m.ID) != id {
			return nil, errWire
		}
		if m.Error != nil {
			return nil, errors.New("code tool rejected MCP request; check installed version and arguments")
		}
		if len(m.Result) == 0 || m.Result[0] != '{' {
			return nil, errWire
		}
		return m.Result, nil
	}
}

func readBoundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	if limit <= 0 {
		return nil, errWire
	}
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		buf = append(buf, frag...)
		if len(buf) > limit {
			return nil, errWire
		}
		if err == nil {
			return buf, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return buf, nil
			}
			return nil, err
		}
	}
}

func (s *pooledServer) initialize(ctx context.Context) error {
	type res struct{ err error }
	ch := make(chan res, 1)
	go func() {
		if err := s.send(args{"id": 1, "method": "initialize", "params": args{
			"protocolVersion": protocolVersion,
			"capabilities":    args{"roots": args{"listChanged": false}},
			"clientInfo":      args{"name": "botsteam-codequery", "version": "1"},
		}}); err != nil {
			ch <- res{err}
			return
		}
		raw, err := s.readResponse("1")
		if err != nil {
			ch <- res{err}
			return
		}
		var init struct{ ProtocolVersion string }
		if json.Unmarshal(raw, &init) != nil || init.ProtocolVersion != protocolVersion {
			ch <- res{errors.New("incompatible MCP protocol version")}
			return
		}
		ch <- res{s.send(args{"method": "notifications/initialized"})}
	}()
	select {
	case r := <-ch:
		return r.err
	case <-ctx.Done():
		s.shutdown()
		<-ch
		return ctx.Err()
	}
}

func (s *pooledServer) execute(ctx context.Context, calls []toolCall) (Result, error) {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	if s.closed.Load() || !s.alive() {
		return Result{}, errors.New("pooled code server unavailable")
	}
	type outcome struct {
		r Result
		e error
	}
	ch := make(chan outcome, 1)
	go func() {
		var batch Result
		for _, c := range calls {
			id := s.nextID
			s.nextID++
			if err := s.send(args{"id": id, "method": "tools/call", "params": args{"name": c.op, "arguments": c.args}}); err != nil {
				ch <- outcome{e: err}
				return
			}
			raw, err := s.readResponse(strconv.Itoa(id))
			if err != nil {
				ch <- outcome{e: err}
				return
			}
			r, err := decodeResult(c.op, raw, maxText/len(calls))
			if err != nil {
				ch <- outcome{e: err}
				return
			}
			if len(calls) == 1 {
				ch <- outcome{r: r}
				return
			}
			batch.Results = append(batch.Results, r)
		}
		ch <- outcome{r: batch}
	}()
	select {
	case o := <-ch:
		if o.e == nil {
			reused := s.served
			o.r.PoolReused = &reused
			s.served = true
		}
		return o.r, o.e
	case <-ctx.Done():
		// Terminate process immediately so blocked readResponse unblocks cleanly.
		if s.sup != nil {
			s.sup.RequestStop()
		}
		_ = s.in.Close()
		_ = s.out.Close()
		<-ch
		return Result{}, ctx.Err()
	}
}

func hashStrings(items []string) string {
	h := sha256.New()
	for _, s := range items {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
