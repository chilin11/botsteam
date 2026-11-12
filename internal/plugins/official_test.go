package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Check the actual bundled manifests with the real host parser. Fixture
// executable bytes are deliberately never executed by this test.
func TestOfficialSourceManifests(t *testing.T) {
	source := "../../resources/plugins"
	packages, err := readBundledIndex(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) != 5 {
		t.Fatalf("expected 3 official plugins and 2 examples, got %d", len(packages))
	}
	root := t.TempDir()
	official := 0
	for _, pkg := range packages {
		if pkg.Kind == "official" {
			official++
		}
		raw, err := os.ReadFile(filepath.Join(source, pkg.ID, "plugin.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest Manifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.Command != pkg.Command {
			t.Fatalf("command mismatch: %s", pkg.ID)
		}
		dir := filepath.Join(root, pkg.ID)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		manifest.Command = testCommand()
		raw, _ = json.Marshal(manifest)
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, testCommand()), []byte("fixture only"), 0700); err != nil {
			t.Fatal(err)
		}
		info, err := (&Manager{}).inspect(dir)
		if err != nil {
			t.Fatalf("%s: %v", pkg.ID, err)
		}
		if pkg.Kind == "official" {
			for _, tool := range info.Tools {
				if tool.schema == nil {
					t.Errorf("%s/%s missing schema", pkg.ID, tool.Name)
				}
			}
		}
	}
	if official != 3 {
		t.Fatalf("official count: %d", official)
	}
}
