package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
	"botsteam/internal/store"
)

type steerTimeoutTransport struct {
	in     *io.PipeWriter
	out    *io.PipeReader
	source *io.PipeWriter
}

func (p *steerTimeoutTransport) Stdin() io.WriteCloser { return p.in }
func (p *steerTimeoutTransport) Stdout() io.ReadCloser { return p.out }
func (p *steerTimeoutTransport) Stop(context.Context) error {
	p.in.Close()
	p.source.Close()
	return nil
}
func (p *steerTimeoutTransport) Wait() error { return nil }

func TestSteerConfirmedAfterTimeoutUnblocksNextMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	s, err := store.Open(filepath.Join(t.TempDir(), "steer.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task := &core.Task{ID: "task_timeout", ProjectID: "proj_botsteam", Title: "test", Mode: core.ModeDirect, AssignedEmployeeID: "bot_frontend"}
	if err = s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	transport := &steerTimeoutTransport{inW, outR, outW}
	var calls atomic.Int32
	go func() {
		scanner := bufio.NewScanner(inR)
		defer inR.Close()
		enc := json.NewEncoder(outW)
		for scanner.Scan() {
			var cmd map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &cmd)
			if cmd["type"] == "steer" {
				if calls.Add(1) == 1 {
					time.Sleep(3200 * time.Millisecond)
				}
				_ = enc.Encode(map[string]any{"type": "message_end", "message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": cmd["message"]}}}})
			}
			disposition := "queued"
			if cmd["type"] == "prompt" {
				disposition = "accepted"
			}
			_ = enc.Encode(map[string]any{"id": cmd["id"], "type": "response", "command": cmd["type"], "success": true, "data": map[string]any{"disposition": disposition}})
		}
	}()
	client, err := piruntime.NewClient(piruntime.Config{TransportFactory: func(context.Context, piruntime.Config, io.Writer) (piruntime.ProcessTransport, error) {
		return transport, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.Prompt(ctx, "original"); err != nil {
		t.Fatal(err)
	}
	e := &Engine{store: s, opts: Options{CleanupTimeout: time.Second}, jobs: map[string]*job{}, activeRuns: map[string]*piruntime.Client{task.ID: client}, stopping: map[string]bool{}}
	j := e.newJobLocked(ctx, task)
	j.runID = "run_timeout"
	j.phase = "running"
	defer j.cancel()
	events := make(chan piruntime.EventRecord, 10)
	client.SubscribeEventsReliable(events)
	defer client.UnsubscribeEvents(events)
	first, err := e.SteerTask(ctx, task.ID, SteerRequest{Message: "first"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if err = e.observeSteer(task.ID, j.runID, ev.Raw); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	m, err := s.GetSteer(ctx, first.ID)
	if err != nil || m.Status != "delivered" {
		t.Fatalf("first: %+v %v", m, err)
	}
	second, err := e.SteerTask(ctx, task.ID, SteerRequest{Message: "second"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		m, err = s.GetSteer(ctx, second.ID)
		if err != nil {
			t.Fatal(err)
		}
		if m.Status == "sent" && calls.Load() == 2 {
			return
		}
		if calls.Load() > 2 {
			t.Fatalf("unexpected duplicate RPCs: %d", calls.Load())
		}
	}
	t.Fatalf("confirmed first message blocked second: %+v calls=%d", m, calls.Load())
}
