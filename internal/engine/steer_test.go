package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

func TestSteerWakeDrainsCoalescedQueueAndFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	e, s, task, j := planFixtureAs(t, core.ModeDirect, "bot_frontend")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	transport := &steerTimeoutTransport{inW, outR, outW}
	calls := make(chan string, 8)
	go func() {
		defer inR.Close()
		scanner := bufio.NewScanner(inR)
		enc := json.NewEncoder(outW)
		for scanner.Scan() {
			var req struct{ ID, Type, Message string }
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				return
			}
			disposition := "accepted"
			if req.Type == "steer" {
				calls <- req.Message
				disposition = "queued"
			}
			if enc.Encode(map[string]any{"id": req.ID, "type": "response", "command": req.Type, "success": true, "data": map[string]string{"disposition": disposition}}) != nil {
				return
			}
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
	if _, err = client.Prompt(ctx, "prompt"); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	j.runID = "wake-run"
	e.activeRuns[task.ID] = client
	e.mu.Unlock()
	defer e.blockSteers(j)
	e.blockSteers(j)
	f := &runEventFence{clock: &attemptClock{}}
	e.runFences.Store("wake-run", f)
	defer e.runFences.Delete("wake-run")
	batch := e.newEventBatch(task.ID, "wake-run")
	defer batch.close()
	batch.add("text_delta", "first", time.Now(), true)
	batch.add("text_delta", "before-steer", time.Now(), true)
	for _, msg := range []string{"first", "second", "third"} {
		if _, err = e.SteerTask(ctx, task.ID, SteerRequest{Message: msg}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.ListEvents(ctx, task.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var prior bool
	for _, ev := range rows {
		if ev.Payload == "before-steer" {
			prior = true
		}
		if ev.Type == "steer_queued" && !prior {
			t.Fatal("queued steer overtook text")
		}
	}
	if !prior || len(calls) != 0 {
		t.Fatal("blocked worker or fence", prior, len(calls))
	}
	e.enableSteers(j)
	for _, want := range []string{"first", "second", "third"} {
		select {
		case msg := <-calls:
			if !strings.HasSuffix(msg, "\n"+want) {
				t.Fatal(msg, want)
			}
		case <-time.After(time.Second):
			t.Fatal("coalesced wake lost", want)
		}
	}
	// Wait for the final RPC to return and the worker to reach its empty probe.
	e.blockSteers(j)
	e.mu.Lock()
	j.steerBlocked = false
	e.mu.Unlock()
	if _, err = s.QueueSteer(ctx, "steer_missed", task.ID, "wake-run", "missed"); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-calls:
		if !strings.HasSuffix(msg, "\nmissed") {
			t.Fatal(msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missed wake not recovered")
	}
}
