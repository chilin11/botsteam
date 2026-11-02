package remotessh

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRemoteSessionRequiresExactConfirmedHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("remote Windows helpers are unsupported")
	}
	for _, tc := range []string{"valid", "missing", "wrong-id", "wrong-root", "header-only", "malformed", "symlink", "ambiguous", "fresh-collision"} {
		t.Run(tc, func(t *testing.T) {
			private := t.TempDir()
			if err := os.Chmod(private, 0700); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			req := StartRequest{SessionKey: "worker", SessionID: "bt_selected", SessionMustExist: true}
			history := filepath.Join(private, "sessions", req.SessionKey)
			if err := os.MkdirAll(history, 0700); err != nil {
				t.Fatal(err)
			}
			name := filepath.Join(history, "2026-11-02_"+req.SessionID+".jsonl")
			header := map[string]any{"type": "session", "version": 3, "id": req.SessionID, "cwd": root}
			if tc == "wrong-id" {
				header["id"] = "another"
			}
			if tc == "wrong-root" {
				header["cwd"] = "/different"
			}
			b, _ := json.Marshal(header)
			data := append(b, []byte("\n{\"type\":\"message\",\"message\":{\"role\":\"user\",\"content\":[]}}\n")...)
			if tc == "header-only" {
				data = append(b, '\n')
			}
			if tc == "malformed" {
				data = append(b, []byte("\nnot json\n")...)
			}
			if tc == "missing" {
				name = filepath.Join(history, "unrelated.jsonl")
			}
			if err := os.WriteFile(name, data, 0600); err != nil {
				t.Fatal(err)
			}
			if tc == "symlink" {
				if err := os.Rename(name, name+".other"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(name+".other", name); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			if tc == "ambiguous" {
				if err := os.WriteFile(filepath.Join(history, "other_"+req.SessionID+".jsonl"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "fresh-collision" {
				req.SessionMustExist = false
			}
			args, err := privateSessionArgs(private, req, root)
			if tc == "valid" {
				if err != nil || len(args) != 4 || args[2] != "--session" || args[3] != name {
					t.Fatalf("exact history not selected: %v, %v", args, err)
				}
			} else if err == nil {
				t.Fatalf("unsafe history accepted: %v", args)
			}
		})
	}
}

func TestFreshRemoteSessionDoesNotSelectOrphanedHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("remote Windows helpers are unsupported")
	}
	private := t.TempDir()
	if err := os.Chmod(private, 0700); err != nil {
		t.Fatal(err)
	}
	req := StartRequest{SessionKey: "worker", SessionID: "bt_new"}
	args, err := privateSessionArgs(private, req, t.TempDir())
	if err != nil || len(args) != 4 || args[2] != "--session-id" || args[3] != req.SessionID || !strings.HasSuffix(args[1], filepath.Join("sessions", "worker")) {
		t.Fatalf("fresh args: %v, %v", args, err)
	}
}
