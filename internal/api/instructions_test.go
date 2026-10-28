package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"botsteam/internal/permissions"
)

func TestRuntimeInstructionFilesImmutable(t *testing.T) {
	root := t.TempDir()
	s := &Server{}
	run := permissions.Run{Root: root}
	for _, name := range []string{"AGENTS.md", "nested/AGENTS.override.md", "SYSTEM.md", "APPEND_SYSTEM.md", "CLAUDE.md", "nested/SKILL.md", "agents.MD"} {
		for _, tool := range []string{"write", "edit"} {
			args, _ := json.Marshal(map[string]string{"path": name})
			if _, _, _, err := s.builtinPermission(run, tool, args); err == nil {
				t.Errorf("%s may mutate %s", tool, name)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("frozen"), 0600); err != nil {
		t.Fatal(err)
	}
	cap, _, _, err := s.builtinPermission(run, "read", json.RawMessage(`{"path":"AGENTS.md"}`))
	if err != nil || cap != "file_read" {
		t.Fatalf("reading instructions blocked: %s %v", cap, err)
	}
	cap, _, _, err = s.builtinPermission(run, "write", json.RawMessage(`{"path":"src/index.ts"}`))
	if err != nil || cap != "file_write" {
		t.Fatalf("normal edits no longer request authorization: %s %v", cap, err)
	}
	cap, _, _, err = s.builtinPermission(run, "bash", json.RawMessage(`{"command":"go test ./..."}`))
	if err != nil || cap != "shell" {
		t.Fatal("shell authorization bypassed")
	}
}
