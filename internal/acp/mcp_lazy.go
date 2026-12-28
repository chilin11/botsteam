package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"botsteam/internal/process"
)

type mcpCatalog struct {
	Initialize json.RawMessage   `json:"initialize"`
	Tools      []json.RawMessage `json:"tools"`
}

func mcpLazyMain(args []string, in io.Reader, out io.Writer) error {
	var catalog mcpCatalog
	if len(args) < 2 || args[1] == "" || json.Unmarshal([]byte(os.Getenv(mcpCatalogEnv)), &catalog) != nil || len(catalog.Tools) == 0 {
		return errors.New("invalid MCP catalog")
	}
	if os.Unsetenv(mcpCatalogEnv) != nil || (args[0] != "" && os.Chdir(args[0]) != nil) {
		return errors.New("MCP setup failed")
	}
	// Both the relay and the server run under agy's inherited account sandbox.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A pipe closed by agy must not interrupt group cleanup with SIGPIPE.
	signal.Ignore(syscall.SIGPIPE)
	return relayStdio(ctx, in, out, catalog, args[1:])
}

func mcpMessages(ctx context.Context, in io.Reader) <-chan wireMessage {
	ch := make(chan wireMessage)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), maxLineBytes)
		for sc.Scan() {
			if len(sc.Bytes()) == 0 {
				continue
			}
			var msg wireMessage
			if json.Unmarshal(sc.Bytes(), &msg) != nil || msg.JSONRPC != "2.0" {
				return
			}
			select {
			case ch <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

type mcpUpstream struct {
	supervisor *process.Supervisor
	send       chan wireMessage
	messages   <-chan wireMessage
	failed     chan struct{}
}

func startMCPServer(ctx context.Context, argv []string) (*mcpUpstream, error) {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return nil, err
	}
	cmd, err := mcpServerCommand(path, argv)
	if err != nil {
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	sup, err := process.StartNested(cmd)
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	up := &mcpUpstream{supervisor: sup, send: make(chan wireMessage, 64), messages: mcpMessages(ctx, stdout), failed: make(chan struct{})}
	// A server that stops reading must not prevent EOF/cancellation from reaching
	// the owner of pending IDs. Closing the group releases a blocked pipe write.
	go func() {
		defer close(up.failed)
		defer stdin.Close()
		enc := json.NewEncoder(stdin)
		for {
			select {
			case <-ctx.Done():
				return
			case message := <-up.send:
				if enc.Encode(message) != nil {
					return
				}
			}
		}
	}()
	return up, nil
}

func (up *mcpUpstream) write(m wireMessage) bool {
	select {
	case up.send <- m:
		return true
	default:
		return false
	}
}

// One actor owns the connection and pending IDs. An initialize reply from the
// real server is consumed here, never mistaken for a second client response.
func relayStdio(parent context.Context, in io.Reader, out io.Writer, catalog mcpCatalog, argv []string) (err error) {
	ctx, cancel := context.WithCancel(parent)
	downstream := mcpMessages(ctx, in)
	enc := json.NewEncoder(out)
	var up *mcpUpstream
	var incoming <-chan wireMessage
	var failed <-chan struct{}
	var deadline <-chan time.Time
	var init, initialized wireMessage
	var queued []wireMessage
	pending := map[string]json.RawMessage{}
	reject := func(id json.RawMessage, code int, message string) error {
		return enc.Encode(wireMessage{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: code, Message: message}})
	}
	defer func() {
		for _, id := range pending {
			_ = reject(id, -32000, "MCP transport closed; outcome unknown, do not replay")
		}
		cancel()
		if up != nil {
			if stopErr := up.supervisor.Stop(context.Background()); stopErr != nil {
				err = stopErr
			}
			<-up.failed
		}
	}()
	list, _ := json.Marshal(map[string]any{"tools": catalog.Tools})
	var expected struct {
		Version string `json:"protocolVersion"`
	}
	if json.Unmarshal(catalog.Initialize, &expected) != nil || expected.Version == "" {
		return errors.New("invalid MCP initialization")
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-deadline:
			return nil
		case <-failed:
			return nil
		case m, ok := <-downstream:
			if !ok {
				return nil
			}
			request := m.Method != "" && len(m.ID) > 0
			var answer json.RawMessage
			switch m.Method {
			case "initialize":
				init = m
				answer = catalog.Initialize
			case "notifications/initialized":
				initialized = m
				continue
			case "tools/list":
				answer = list
			case "ping":
				answer = json.RawMessage(`{}`)
			case "tools/call":
				if !request {
					continue
				}
				if _, duplicate := pending[string(m.ID)]; duplicate {
					return nil
				}
				pending[string(m.ID)] = m.ID
				if len(pending) > 60 || len(queued) >= 60 || init.Method == "" || initialized.Method == "" {
					return nil
				}
				if up == nil {
					var startErr error
					up, startErr = startMCPServer(ctx, argv)
					if startErr != nil {
						return errors.New("MCP server unavailable")
					}
					incoming, failed = up.messages, up.failed
					timer := time.NewTimer(30 * time.Second)
					defer timer.Stop()
					deadline = timer.C
					up.write(init)
				}
				if deadline != nil {
					queued = append(queued, m)
					continue
				}
			default:
				if up == nil {
					if request && reject(m.ID, -32601, "unsupported MCP method") != nil {
						return nil
					}
					continue
				}
				if m.Method == "notifications/cancelled" && deadline != nil {
					var params struct {
						ID json.RawMessage `json:"requestId"`
					}
					if json.Unmarshal(m.Params, &params) == nil {
						for i := range queued {
							if len(params.ID) > 0 && string(queued[i].ID) == string(params.ID) {
								queued[i] = wireMessage{}
								delete(pending, string(params.ID))
								if reject(params.ID, -32800, "MCP request cancelled before dispatch") != nil {
									return nil
								}
								break
							}
						}
					}
					continue
				}
				if request {
					if deadline != nil {
						if reject(m.ID, -32601, "unsupported MCP method") != nil {
							return nil
						}
						continue
					}
					pending[string(m.ID)] = m.ID
					if len(pending) > 60 {
						return nil
					}
				}
			}
			if answer != nil {
				if request && enc.Encode(wireMessage{JSONRPC: "2.0", ID: m.ID, Result: answer}) != nil {
					return nil
				}
			} else if !up.write(m) {
				return nil
			}
		case m, ok := <-incoming:
			if !ok {
				return nil
			}
			if m.Method == "" {
				if deadline != nil {
					var live struct {
						Version      string `json:"protocolVersion"`
						Capabilities struct {
							Tools json.RawMessage `json:"tools"`
						} `json:"capabilities"`
					}
					if string(m.ID) != string(init.ID) || m.Error != nil || json.Unmarshal(m.Result, &live) != nil || live.Version != expected.Version || len(live.Capabilities.Tools) == 0 {
						return nil
					}
					deadline = nil
					if !up.write(initialized) {
						return nil
					}
					for _, q := range queued {
						if _, ok := pending[string(q.ID)]; ok && !up.write(q) {
							return nil
						}
					}
					queued = nil
					continue
				}
				if _, ok := pending[string(m.ID)]; !ok {
					continue
				}
				delete(pending, string(m.ID))
			}
			if enc.Encode(m) != nil {
				return nil
			}
		}
	}
}
