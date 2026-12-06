package sshmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type replyLines chan string

func (lines replyLines) Write(p []byte) (int, error) { lines <- string(p); return len(p), nil }

func cancelFrame(id string) string {
	return `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + id + `,"reason":"client cancelled"}}`
}

func TestStdioRelayCancelsPendingApproval(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(fmt.Sprint("disconnect=", disconnect), func(t *testing.T) {
			waiting, finished, approved := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var invoked, executed atomic.Int32
			socket, _ := host(t, t.Context(), func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
				if invoked.Add(1) == 1 {
					close(waiting)
					defer close(finished)
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-approved:
					executed.Add(1)
					return "executed", nil
				}
			})
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			lines, done := make(replyLines, 8), make(chan struct{})
			go func() { defer close(done); _ = Relay(socket, r, lines) }()
			send := func(s string) {
				t.Helper()
				if _, err := fmt.Fprintln(w, s); err != nil {
					t.Fatal(err)
				}
			}
			command := func(id int) string { return toolFrame(id, "ssh_command", `{"command":"true"}`) }
			send(command(1))
			await(t, waiting)
			// Cancellation with the same ID on a different connection has no authority.
			exchange(t, socket, cancelFrame("1"), msg(20, "ping", "{}"))
			select {
			case <-finished:
				t.Fatal("cancelled by a different client")
			default:
			}
			send(command(2)) // queued behind the pending approval
			if disconnect {
				w.Close()
			} else {
				send(cancelFrame("2"))
				send(cancelFrame("1"))
			}
			await(t, finished)
			close(approved) // a late approval cannot execute either call
			if !disconnect {
				send(msg(3, "ping", "{}"))
				for id := 1; id <= 3; id++ {
					select {
					case line := <-lines:
						var reply struct{ ID int }
						if json.Unmarshal([]byte(line), &reply) != nil || reply.ID != id {
							t.Fatal(line)
						}
						if id < 3 {
							payload(t, []byte(line), true)
						}
					case <-time.After(3 * time.Second):
						t.Fatal("missing response", id)
					}
				}
				w.Close()
			}
			await(t, done)
			if invoked.Load() != 1 || executed.Load() != 0 {
				t.Fatal("abandoned call ran", invoked.Load(), executed.Load())
			}
		})
	}
}

func TestFiniteStdinWaitsForFinalApprovalResponse(t *testing.T) {
	waiting, approve := make(chan struct{}), make(chan struct{})
	socket, _ := host(t, t.Context(), func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		close(waiting)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-approve:
			return "approved", nil
		}
	})
	f, err := os.CreateTemp(t.TempDir(), "requests")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = fmt.Fprintln(f, toolFrame(1, "ssh_command", `{"command":"true"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	lines, done := make(replyLines, 1), make(chan struct{})
	var relayErr error
	go func() { defer close(done); relayErr = Relay(socket, f, lines) }()
	await(t, waiting)
	close(approve)
	await(t, done)
	if relayErr != nil || len(lines) != 1 {
		t.Fatalf("lost last reply: %v, %d responses", relayErr, len(lines))
	}
	payload(t, []byte(<-lines), false)
}
