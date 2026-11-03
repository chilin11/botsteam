//go:build linux || darwin

package remotessh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// pipePeers connects a client peer to a helper handler over in-memory frames.
func pipePeers(t *testing.T, handler func(context.Context, frame) (json.RawMessage, error)) *peer {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	toHelperR, toHelperW := io.Pipe()
	toClientR, toClientW := io.Pipe()
	server := newPeer(ctx, toHelperR, toClientW, 1, func() { toHelperR.Close(); toClientW.Close() }, handler, func(frame) error { return nil })
	client := newPeer(ctx, toClientR, toHelperW, 1, func() { toClientR.Close(); toHelperW.Close() }, func(context.Context, frame) (json.RawMessage, error) {
		return nil, errors.New("client handles no requests")
	}, func(frame) error { return nil })
	t.Cleanup(func() { cancel(); server.fail(context.Canceled); client.fail(context.Canceled) })
	return client
}

func TestReadChunkOverHelperFramesReturnsExactBinary(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	data := bytes.Repeat([]byte{0, 0xfe, 0x7f, 0x80, 0x0a}, MaxChunkBytes/3) // ~2.5 chunks, worst-case base64 frames
	if err := os.WriteFile(filepath.Join(root, "app.apk"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	helper := &helperServer{private: private, ready: true, workspaces: map[string]*FileWorkspace{}, runs: map[string]*helperRun{}}
	t.Cleanup(func() {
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
	var got []byte
	for offset := int64(0); offset < int64(len(data)); {
		chunk, err := workspace.ReadChunk(ctx, "app.apk", offset, MaxChunkBytes)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, chunk.Data...)
		offset += int64(len(chunk.Data))
	}
	if !bytes.Equal(got, data) {
		t.Fatal("binary changed across helper frames")
	}
}

func TestReadChunkOnAnOlderHelperAsksForReinstall(t *testing.T) {
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) {
		return nil, errors.New("helper request kind forbidden")
	})
	workspace := &remoteWorkspace{c: &connection{peer: client}}
	if _, err := workspace.ReadChunk(context.Background(), "a", 0, 1); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("expected ErrHelperOutdated, got %v", err)
	}
}
