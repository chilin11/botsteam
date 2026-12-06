package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// mcpExec runs a project stdio MCP server in its configured cwd. agy spawns
// this helper in place of the server (ACP stdio entries carry no cwd).
func mcpExec(args []string) error {
	if len(args) < 2 || args[1] == "" {
		return errors.New("usage: mcp-exec <cwd> <command> [args...]")
	}
	if args[0] != "" {
		if err := os.Chdir(args[0]); err != nil {
			return fmt.Errorf("MCP server cwd: %w", err)
		}
	}
	path, err := exec.LookPath(args[1])
	if err != nil {
		return fmt.Errorf("MCP server command: %w", err)
	}
	return execReplace(path, args[1:])
}

// mcpHTTPRelay bridges agy's stdio MCP client to a Streamable HTTP server:
// each JSON-RPC line is POSTed; JSON or SSE responses come back as lines.
// The URL and headers come from the environment (never argv).
func mcpHTTPRelay(in io.Reader, out io.Writer) error {
	url := os.Getenv(mcpHTTPURLEnv)
	if url == "" {
		return errors.New("MCP HTTP relay needs a URL")
	}
	headers := map[string]string{}
	if raw := os.Getenv(mcpHTTPHeadsEnv); raw != "" && raw != "null" {
		if err := json.Unmarshal([]byte(raw), &headers); err != nil {
			return errors.New("invalid MCP HTTP headers")
		}
	}
	r := &httpRelay{url: url, headers: headers, out: out, client: &http.Client{}}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), maxLineBytes)
	var wg sync.WaitGroup
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		msg := append([]byte(nil), line...)
		var head struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(msg, &head)
		if head.Method == "initialize" {
			wg.Wait() // the session ID must exist before anything else is sent
			r.send(msg)
			continue
		}
		wg.Add(1)
		go func() { defer wg.Done(); r.send(msg) }()
	}
	wg.Wait()
	r.close()
	return sc.Err()
}

type httpRelay struct {
	url     string
	headers map[string]string
	client  *http.Client

	mu       sync.Mutex // guards session, protocol
	session  string
	protocol string

	wmu sync.Mutex
	out io.Writer
}

func (r *httpRelay) request(method string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, r.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	r.mu.Lock()
	if r.session != "" {
		req.Header.Set("Mcp-Session-Id", r.session)
	}
	if r.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", r.protocol)
	}
	r.mu.Unlock()
	return req, nil
}

func (r *httpRelay) send(msg []byte) {
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	_ = json.Unmarshal(msg, &head)
	fail := func(text string) {
		if len(head.ID) > 0 && head.Method != "" { // only requests get an answer
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": head.ID, "error": map[string]any{"code": -32000, "message": text}})
			r.write(raw)
		}
	}
	req, err := r.request(http.MethodPost, msg)
	if err != nil {
		fail("MCP HTTP request failed")
		return
	}
	res, err := r.client.Do(req)
	if err != nil {
		fail("MCP HTTP server unreachable")
		return
	}
	defer res.Body.Close()
	if id := res.Header.Get("Mcp-Session-Id"); id != "" {
		r.mu.Lock()
		r.session = id
		r.mu.Unlock()
	}
	if res.StatusCode == http.StatusAccepted || res.StatusCode == http.StatusNoContent {
		return
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		fail(fmt.Sprintf("MCP HTTP server returned %d", res.StatusCode))
		return
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if kind == "text/event-stream" {
		r.events(res.Body, head.Method == "initialize")
		return
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxLineBytes))
	if err != nil {
		fail("MCP HTTP response unreadable")
		return
	}
	r.deliver(body, head.Method == "initialize")
}

// events forwards each SSE "data:" payload as one JSON-RPC line.
func (r *httpRelay) events(body io.Reader, initialize bool) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), maxLineBytes)
	var data strings.Builder
	flush := func() {
		if data.Len() > 0 {
			r.deliver([]byte(data.String()), initialize)
			data.Reset()
		}
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	flush()
}

// deliver writes a JSON object, or each element of a batch, as compact lines.
func (r *httpRelay) deliver(body []byte, initialize bool) {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return
	}
	var batch []json.RawMessage
	if body[0] == '[' && json.Unmarshal(body, &batch) == nil {
		for _, m := range batch {
			r.deliver(m, initialize)
		}
		return
	}
	var compact bytes.Buffer
	if json.Compact(&compact, body) != nil {
		return
	}
	if initialize {
		var res struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
		}
		if json.Unmarshal(compact.Bytes(), &res) == nil && res.Result.ProtocolVersion != "" {
			r.mu.Lock()
			r.protocol = res.Result.ProtocolVersion
			r.mu.Unlock()
		}
	}
	r.write(compact.Bytes())
}

func (r *httpRelay) write(line []byte) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	_, _ = r.out.Write(append(line, '\n'))
}

// close ends the server-side session (best effort).
func (r *httpRelay) close() {
	r.mu.Lock()
	session := r.session
	r.mu.Unlock()
	if session == "" {
		return
	}
	if req, err := r.request(http.MethodDelete, nil); err == nil {
		if res, err := r.client.Do(req); err == nil {
			res.Body.Close()
		}
	}
}
