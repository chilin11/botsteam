//go:build linux || darwin

package remotessh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func uploadWorkspace(t *testing.T) (*remoteWorkspace, string) {
	t.Helper()
	root := evalSymlinks(t, t.TempDir())
	private := filepath.Join(t.TempDir(), "private")
	os.Mkdir(private, 0o700)
	helper := &helperServer{private: private, ready: true, workspaces: map[string]*FileWorkspace{}}
	t.Cleanup(func() {
		for _, w := range helper.workspaces {
			w.Close()
		}
	})
	client := pipePeers(t, helper.handle)
	var ref WorkspaceRef
	if err := client.call(context.Background(), "", "resolve", struct {
		Path string `json:"path"`
	}{root}, &ref); err != nil {
		t.Fatal(err)
	}
	return &remoteWorkspace{c: &connection{peer: client}, ref: ref}, root
}

func sendUpload(ctx context.Context, w *remoteWorkspace, path, token string, data []byte) error {
	sum := sha256.Sum256(data)
	for offset := 0; offset < len(data); {
		end := min(offset+MaxChunkBytes, len(data))
		chunk := UploadChunk{Path: path, Token: token, Offset: int64(offset), Data: data[offset:end], Total: int64(len(data))}
		if end == len(data) {
			chunk.SHA256 = hex.EncodeToString(sum[:])
		}
		if err := w.WriteChunk(ctx, chunk); err != nil {
			return err
		}
		offset = end
	}
	return nil
}

func tempUploads(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".botsteam-upload-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// A binary file of several chunks crosses real helper frames, lands exactly,
// never replaces an existing file and leaves no temporary files behind.
func TestUploadChunksOverHelperFrames(t *testing.T) {
	w, root := uploadWorkspace(t)
	ctx := context.Background()
	data := bytes.Repeat([]byte{0, 0xfe, 0x7f, 0x80, 0x0a}, MaxChunkBytes/2) // ~2.5 chunks
	const target = UploadDir + "/conv_1/app release.apk"
	if err := sendUpload(ctx, w, target, strings.Repeat("a", 32), data); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, target))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("uploaded bytes differ: %v", err)
	}
	if err = sendUpload(ctx, w, target, strings.Repeat("b", 32), []byte("other")); !errors.Is(err, ErrExists) {
		t.Fatalf("existing file: %v", err)
	}
	if again, _ := os.ReadFile(filepath.Join(root, target)); !bytes.Equal(again, data) {
		t.Fatal("existing file was replaced")
	}
	if left := tempUploads(t, filepath.Join(root, UploadDir, "conv_1")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestUploadRejectsUnsafeOrInconsistentChunks(t *testing.T) {
	w, root := uploadWorkspace(t)
	ctx := context.Background()
	token := strings.Repeat("c", 32)
	for _, path := range []string{"outside.bin", ".git/hooks/pre-commit", UploadDir + "/../x.bin"} {
		if err := sendUpload(ctx, w, path, token, []byte("x")); err == nil {
			t.Fatalf("wrote %s", path)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "outside.bin")); err == nil {
		t.Fatal("file outside the upload folder")
	}
	// A symlinked upload folder must not redirect the write.
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(root, UploadDir)); err != nil {
		t.Fatal(err)
	}
	if err := sendUpload(ctx, w, UploadDir+"/conv/a.bin", token, []byte("x")); err == nil {
		t.Fatal("followed a symlinked upload folder")
	}
	os.Remove(filepath.Join(root, UploadDir))
	// Out-of-order piece, wrong digest, and abort.
	const target = UploadDir + "/conv/b.bin"
	if err := w.WriteChunk(ctx, UploadChunk{Path: target, Token: token, Offset: 0, Data: []byte("abc"), Total: 6}); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteChunk(ctx, UploadChunk{Path: target, Token: token, Offset: 4, Data: []byte("de"), Total: 6, SHA256: strings.Repeat("0", 64)}); !errors.Is(err, ErrConflict) {
		t.Fatalf("gap accepted: %v", err)
	}
	if left := tempUploads(t, filepath.Join(root, UploadDir, "conv")); len(left) != 0 {
		t.Fatalf("failed upload left %v", left)
	}
	token = strings.Repeat("d", 32)
	w.WriteChunk(ctx, UploadChunk{Path: target, Token: token, Offset: 0, Data: []byte("abc"), Total: 6})
	if err := w.WriteChunk(ctx, UploadChunk{Path: target, Token: token, Offset: 3, Data: []byte("def"), Total: 6, SHA256: strings.Repeat("0", 64)}); err == nil {
		t.Fatal("wrong digest published")
	}
	if _, err := os.Stat(filepath.Join(root, target)); err == nil {
		t.Fatal("file published despite checksum mismatch")
	}
	token = strings.Repeat("e", 32)
	w.WriteChunk(ctx, UploadChunk{Path: target, Token: token, Offset: 0, Data: []byte("abc"), Total: 6})
	if err := w.WriteChunk(ctx, UploadChunk{Path: target, Token: token, Abort: true}); err != nil {
		t.Fatal(err)
	}
	if left := tempUploads(t, filepath.Join(root, UploadDir, "conv")); len(left) != 0 {
		t.Fatalf("abort left %v", left)
	}
}

func TestUploadOnAnOlderHelperAsksForReinstall(t *testing.T) {
	client := pipePeers(t, func(context.Context, frame) (json.RawMessage, error) {
		return nil, errors.New("helper request kind forbidden")
	})
	w := &remoteWorkspace{c: &connection{peer: client}}
	if err := w.WriteChunk(context.Background(), UploadChunk{Path: UploadDir + "/c/a", Token: strings.Repeat("a", 32), Data: []byte("x"), Total: 1}); !errors.Is(err, ErrHelperOutdated) {
		t.Fatalf("expected ErrHelperOutdated, got %v", err)
	}
}
