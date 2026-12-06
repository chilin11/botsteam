package permissions_test

import (
	"context"
	"testing"
	"time"

	"botsteam/internal/permissions"
)

func TestPermissions_Lifecycle(t *testing.T) {
	var audited []permissions.Request
	broker := permissions.New(1*time.Second, func(r permissions.Request) {
		audited = append(audited, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	run := permissions.Run{
		RunID:      "run_1",
		TaskID:     "task_1",
		ProjectID:  "proj_1",
		EmployeeID: "bot_backend",
		Root:       "/tmp/test",
	}

	token, cleanup := broker.Register(ctx, run)
	defer cleanup()

	lookedUp, err := broker.Lookup(token)
	if err != nil || lookedUp.RunID != run.RunID {
		t.Fatalf("lookup failed: %v", err)
	}

	// 1. Approval resolve allow
	askDone := make(chan error, 1)
	go func() {
		askDone <- broker.Ask(ctx, run, "file_write", "test.txt", "writing test file")
	}()

	time.Sleep(20 * time.Millisecond)
	list := broker.List("proj_1")
	if len(list) != 1 || list[0].Status != "pending" {
		t.Fatalf("expected 1 pending request, got %+v", list)
	}
	if pending := broker.PendingRuns(); len(pending) != 1 || !pending[run.RunID] {
		t.Fatalf("pending runs = %v", pending)
	}

	if err := broker.Resolve(list[0].ID, true); err != nil {
		t.Fatalf("resolve failed: %v", err)
	}

	if err := <-askDone; err != nil {
		t.Fatalf("expected ask to succeed on allow: %v", err)
	}
	if pending := broker.PendingRuns(); len(pending) != 0 {
		t.Fatalf("a settled request is still pending: %v", pending)
	}

	// 2. Resolve deny
	go func() {
		askDone <- broker.Ask(ctx, run, "shell", "rm -rf /", "dangerous")
	}()

	time.Sleep(20 * time.Millisecond)
	list = broker.List("proj_1")
	var secondReq *permissions.Request
	for _, r := range list {
		if r.Capability == "shell" && r.Status == "pending" {
			reqCopy := r
			secondReq = &reqCopy
			break
		}
	}
	if secondReq == nil {
		t.Fatalf("expected pending shell request")
	}

	if err := broker.Resolve(secondReq.ID, false); err != nil {
		t.Fatalf("resolve deny failed: %v", err)
	}

	if err := <-askDone; err == nil {
		t.Fatalf("expected error on deny")
	}

	// 3. Cancellation on run end
	cancel()
	time.Sleep(20 * time.Millisecond)
	_, err = broker.Lookup(token)
	if err == nil {
		t.Fatalf("expected lookup error after run context cancellation")
	}
}
