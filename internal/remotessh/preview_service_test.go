//go:build linux || darwin

package remotessh

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPreviewServiceOverHelperFramesStartsStopsAndDiesWithOwner(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	helper := &helperServer{private: private, ready: true, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}}
	t.Cleanup(func() {
		helper.services.StopAll(context.Background())
		for _, w := range helper.workspaces {
			w.Close()
		}
	})
	client := pipePeers(t, helper.handle)
	ctx := context.Background()
	var ref WorkspaceRef
	if err := client.call(ctx, "", "resolve", struct {
		Path string `json:"path"`
	}{root}, &ref); err != nil {
		t.Fatal(err)
	}
	workspace := &remoteWorkspace{c: &connection{peer: client}, ref: ref}
	// The service runs in the root, sees PORT and keeps running after the request.
	st, err := workspace.PreviewService(ctx, "start", PreviewServiceRequest{Command: `pwd > where.txt; echo "port=$PORT"; sleep 30`, Port: 4173})
	if err != nil || !st.Running || st.Port != 4173 {
		t.Fatalf("start = %+v, %v", st, err)
	}
	if _, err := workspace.PreviewService(ctx, "start", PreviewServiceRequest{Command: "sleep 1"}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("a second running service must be rejected, got %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err = workspace.PreviewService(ctx, "status", PreviewServiceRequest{})
		if err == nil && strings.Contains(st.Output, "port=4173") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never showed output: %+v %v", st, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if where, _ := os.ReadFile(filepath.Join(root, "where.txt")); strings.TrimSpace(string(where)) != root {
		t.Fatalf("service ran in %q, want %q", where, root)
	}
	st, err = workspace.PreviewService(ctx, "stop", PreviewServiceRequest{})
	if err != nil || st.Running || !st.Stopped || st.Cleanup != "confirmed" || st.ExitCode == nil {
		t.Fatalf("stop = %+v, %v", st, err)
	}
	// An exited service can be replaced; the owner's StopAll ends it.
	st, err = workspace.PreviewService(ctx, "start", PreviewServiceRequest{Command: "sleep 30"})
	if err != nil || !st.Running {
		t.Fatalf("restart = %+v, %v", st, err)
	}
	if err := helper.services.StopAll(ctx); err != nil {
		t.Fatal(err)
	}
	if st = helper.services.Status(ref.RootIdentity); st.Running {
		t.Fatalf("owner shutdown left the service running: %+v", st)
	}
	// Bad requests never start anything.
	for _, bad := range []PreviewServiceRequest{{Command: ""}, {Command: "x", Port: 70000}, {Command: strings.Repeat("a", 5000)}} {
		if _, err := workspace.PreviewService(ctx, "start", bad); err == nil {
			t.Fatalf("invalid request accepted: %+v", bad)
		}
	}
	other := &remoteWorkspace{c: &connection{peer: client}, ref: WorkspaceRef{Kind: "ssh", CanonicalRoot: root, RootIdentity: "forged"}}
	if _, err := other.PreviewService(ctx, "start", PreviewServiceRequest{Command: "true"}); err == nil {
		t.Fatal("unresolved workspace accepted")
	}
}

func TestPreviewServiceAndPortsOnAnOlderHelperAskForReinstall(t *testing.T) {
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) {
		return nil, errors.New("helper request kind forbidden")
	})
	workspace := &remoteWorkspace{c: &connection{peer: client}}
	if _, err := workspace.PreviewService(context.Background(), "status", PreviewServiceRequest{}); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("expected ErrHelperOutdated, got %v", err)
	}
}

func TestPortsOverHelperFrames(t *testing.T) {
	helper := &helperServer{ready: true, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}}
	client := pipePeers(t, helper.handle)
	var out []ListeningPort
	err := client.call(context.Background(), "", "ports", struct{}{}, &out)
	if _, statErr := os.Stat("/proc/net/tcp"); statErr != nil {
		if err == nil || !strings.Contains(err.Error(), "Linux") {
			t.Fatalf("hosts without /proc must say unsupported, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
}
