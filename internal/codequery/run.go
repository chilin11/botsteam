// Package codequery runs one approved code-navigation operation against a fixed
// installed MCP server. The server and its language backends run with the user's
// OS permissions: this is a tool approval boundary, not a filesystem sandbox.
package codequery

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Run starts exactly one server for the approved read or read batch, then tears
// down the session (including its child process group) even on success.
func Run(ctx context.Context, root string, q Request) (Result, error) {
	var zero Result
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if root == "" {
		return zero, errors.New("project root is required")
	}
	abs, e := filepath.Abs(root)
	if e != nil {
		return zero, errors.New("invalid project root")
	}
	st, e := os.Lstat(abs)
	if e != nil || !st.IsDir() {
		return zero, errors.New("expected a project directory (not a symlink)")
	}
	root, e = filepath.EvalSymlinks(abs)
	if e != nil {
		return zero, errors.New("invalid project directory")
	}
	p, e := prepare(root, q)
	if e != nil {
		return zero, e
	}
	return runPlan(ctx, root, q, p, searchDirs(root))
}

func runPlan(ctx context.Context, root string, q Request, p plan, dirs []string) (Result, error) {
	var zero Result
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	exe, e := findExecutable(root, dirs, p.name)
	if e != nil {
		return zero, e
	}
	env := childEnv(root, dirs)
	cwd := root
	if p.name != "gopls" {
		// Never discover a project's sgconfig.yml, Python modules or console scripts via cwd.
		tmp, e := os.MkdirTemp("", "botsteam-codequery-")
		if e != nil {
			return zero, errors.New("cannot create private tool directory")
		}
		defer os.RemoveAll(tmp)
		tmp, e = filepath.EvalSymlinks(tmp)
		if e != nil || within(root, tmp) {
			return zero, errors.New("private tool directory must be outside project")
		}
		cwd = tmp
		if p.name == "ast-grep-server" {
			cli, e := findExecutable(root, dirs, "ast-grep")
			if e != nil {
				return zero, e
			}
			quoted := "'" + strings.ReplaceAll(cli, "'", `'\''`) + "'"
			if runtime.GOOS == "windows" {
				quoted = `"` + cli + `"`
			}
			env = append(env, "AST_GREP_PATH="+quoted)
		} else {
			// Serena defaults to trusting all project activation commands and reading project-local caches.
			// Override both in a fresh home; pre-create metadata to prevent its .serena fallback.
			metadata := filepath.Join(tmp, "project")
			if serenaProject(root, tmp, metadata, p, dirs) != nil {
				return zero, errors.New("cannot prepare private Serena configuration")
			}
			env = append(env, "SERENA_HOME="+tmp)
		}
	}
	cmd := exec.Command(exe, p.argv...)
	cmd.Dir = cwd
	cmd.Env = env // nil stderr goes to the null device; never return raw server errors.
	configureProcess(cmd)
	in, e := cmd.StdinPipe()
	if e != nil {
		return zero, errors.New("cannot open tool stdin")
	}
	defer in.Close()
	out, e := cmd.StdoutPipe()
	if e != nil {
		return zero, errors.New("cannot open tool stdout")
	}
	defer out.Close()
	if e = cmd.Start(); e != nil {
		return zero, fmt.Errorf("cannot start installed %s; check its executable and dependencies", p.name)
	}
	kill, e := ownProcess(cmd)
	if e != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return zero, errors.New("cannot own tool process tree")
	}
	type outcome struct {
		r Result
		e error
	}
	done := make(chan outcome, 1)
	calls := p.calls
	if len(calls) == 0 {
		calls = []toolCall{{q.Operation, p.args}}
	}
	go func() { r, e := session(root, calls, in, out); done <- outcome{r, e} }()
	var o outcome
	ended := false
	select {
	case o = <-done:
		ended = true
	case <-ctx.Done():
	}
	kill()
	in.Close()
	out.Close()
	cmd.Wait()
	if !ended {
		<-done
	}
	if e := ctx.Err(); e != nil {
		return zero, e
	}
	return o.r, o.e
}

const protocolVersion = "2025-06-18"
const maxWire = 2 << 20

var errWire = errors.New("invalid or oversized MCP response from code tool")

func session(root string, calls []toolCall, in io.Writer, out io.Reader) (Result, error) {
	var zero Result
	enc := json.NewEncoder(in)
	scan := bufio.NewScanner(io.LimitReader(out, maxWire+1))
	scan.Buffer(make([]byte, 4096), maxWire)
	frames, wire := 0, 0
	send := func(m args) error {
		m["jsonrpc"] = "2.0"
		if enc.Encode(m) != nil {
			return errors.New("code tool closed its input")
		}
		return nil
	}
	read := func(id string) (json.RawMessage, error) {
		for scan.Scan() {
			frames++
			wire += len(scan.Bytes()) + 1
			if frames > 256 || wire > maxWire {
				return nil, errWire
			}
			var m struct {
				JSONRPC           string
				Method            string
				ID, Result, Error json.RawMessage
			}
			if json.Unmarshal(scan.Bytes(), &m) != nil || m.JSONRPC != "2.0" {
				return nil, errWire
			}
			if m.Method != "" {
				if len(m.ID) == 0 {
					continue
				}
				reply := args{"id": m.ID}
				switch m.Method {
				case "roots/list":
					reply["result"] = args{"roots": []args{{"uri": rootURI(root), "name": "project"}}}
				case "ping":
					reply["result"] = args{}
				default:
					reply["error"] = args{"code": -32601, "message": "Method not found"}
				}
				if e := send(reply); e != nil {
					return nil, e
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
		return nil, errors.New("code tool closed stdout or exceeded response limit; check server and language dependencies")
	}
	if e := send(args{"id": 1, "method": "initialize", "params": args{"protocolVersion": protocolVersion, "capabilities": args{"roots": args{"listChanged": false}}, "clientInfo": args{"name": "botsteam-codequery", "version": "1"}}}); e != nil {
		return zero, e
	}
	raw, e := read("1")
	if e != nil {
		return zero, e
	}
	var init struct{ ProtocolVersion string }
	if json.Unmarshal(raw, &init) != nil || init.ProtocolVersion != protocolVersion {
		return zero, errors.New("incompatible MCP protocol version")
	}
	if e = send(args{"method": "notifications/initialized"}); e != nil {
		return zero, e
	}
	var batch Result
	for i, c := range calls {
		id := i + 2
		if e = send(args{"id": id, "method": "tools/call", "params": args{"name": c.op, "arguments": c.args}}); e != nil {
			return zero, e
		}
		raw, e := read(strconv.Itoa(id))
		if e != nil {
			return zero, e
		}
		r, e := decodeResult(c.op, raw, maxText/len(calls))
		if e != nil {
			return zero, e
		}
		if len(calls) == 1 {
			return r, nil
		}
		batch.Results = append(batch.Results, r)
	}
	return batch, nil
}

func decodeResult(op string, raw json.RawMessage, limit int) (Result, error) {
	var zero Result
	var call struct {
		IsError bool
		Content []struct{ Type, Text string }
	}
	if json.Unmarshal(raw, &call) != nil {
		return zero, errWire
	}
	if call.IsError {
		return zero, fmt.Errorf("%s failed; check query arguments and installed language dependencies", op)
	}
	if call.Content == nil {
		return zero, errWire
	}
	var b strings.Builder
	for _, item := range call.Content {
		if item.Type != "text" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(item.Text)
		if b.Len() > limit {
			text := b.String()[:limit]
			for !utf8.ValidString(text) {
				text = text[:len(text)-1]
			}
			return Result{Text: text, Truncated: true}, nil
		}
	}
	return Result{Text: b.String()}, nil
}
func rootURI(root string) string {
	p := filepath.ToSlash(root)
	if strings.HasPrefix(p, "//") {
		host, path, _ := strings.Cut(p[2:], "/")
		return (&url.URL{Scheme: "file", Host: host, Path: "/" + path}).String()
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}
