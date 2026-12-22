package piruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Pi compiles a TypeScript extension on load and caches it by path. Every Run
// uses a new private path, so whatever Pi compiles is compiled again each time.
func TestBundledPiCompilesOnlyTheSmallExtensionEntry(t *testing.T) {
	pi, _ := filepath.Abs("../../resources/pi-engine/pi")
	extension, _ := filepath.Abs("../../resources/extensions/control-entry.ts")
	if _, err := os.Stat(pi); err != nil {
		t.Skip("bundled platform Pi unavailable")
	}
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := NewClient(Config{PiPath: pi, WorkDir: t.TempDir(), ExtensionPath: extension, Env: map[string]string{"BOTSTEAM_BRIDGE_URL": "http://127.0.0.1:1/api/runtime", "BOTSTEAM_RUN_TOKEN": "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.GetState(ctx); err != nil {
		t.Fatalf("extension did not load: %v", err)
	}
	compiled, _ := filepath.Glob(filepath.Join(temp, "jiti", "*"))
	for _, path := range compiled {
		if info, err := os.Stat(path); err != nil || info.Size() > 4<<10 {
			t.Fatalf("Pi compiled more than the entry: %s %v", path, err)
		}
	}
	if len(compiled) != 1 {
		t.Fatalf("compiled files = %v, want only the entry", compiled)
	}
	if err = client.Close(); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(temp, "jiti", "*")); len(left) != 0 {
		t.Fatalf("compiled entry left behind: %v", left)
	}
}
