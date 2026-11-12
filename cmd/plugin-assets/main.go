// Command plugin-assets builds the official plugins and dual-protocol examples.
// resources/plugins/bundled.json is the single source of package membership.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"botsteam/internal/plugins"
)

func main() {
	out := flag.String("out", "build/plugins", "generated output directory (not installed plugins)")
	flag.Parse()
	if err := build(*out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func build(out string) error {
	goBin := os.Getenv("GO")
	if goBin == "" {
		goBin = "go"
	}
	target, err := exec.Command(goBin, "env", "GOOS").Output()
	if err != nil {
		return err
	}
	suffix := ""
	if strings.TrimSpace(string(target)) == "windows" {
		suffix = ".exe"
	}
	raw, err := os.ReadFile("resources/plugins/bundled.json")
	if err != nil {
		return err
	}
	var index plugins.BundledIndex
	if err := json.Unmarshal(raw, &index); err != nil {
		return err
	}
	if index.Version != 1 || len(index.Packages) == 0 {
		return fmt.Errorf("invalid source bundled index")
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	// Builds each executable once (the two examples share one executable).
	temp, err := os.MkdirTemp(os.Getenv("PI_SCRATCH_DIR"), "botsteam-plugin-assets-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	built := map[string][]byte{}
	seen := map[string]bool{}
	for i, pkg := range index.Packages {
		if seen[pkg.ID] || !safeName(pkg.ID) || !safeName(pkg.Command) || (pkg.Kind != "official" && pkg.Kind != "example") {
			return fmt.Errorf("invalid source package %q", pkg.ID)
		}
		seen[pkg.ID] = true
		command := pkg.Command + suffix
		binary := built[pkg.Command]
		if binary == nil {
			path := filepath.Join(temp, command)
			cmd := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", path, "./cmd/"+pkg.Command)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return err
			}
			binary, err = os.ReadFile(path)
			if err != nil {
				return err
			}
			built[pkg.Command] = binary
		}
		dir := filepath.Join(out, pkg.ID)
		if st, e := os.Lstat(dir); e == nil && (!st.IsDir() || st.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("generated package must be a real directory: %s", pkg.ID)
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		manifestBytes, err := os.ReadFile(filepath.Join("resources/plugins", pkg.ID, "plugin.json"))
		if err != nil {
			return err
		}
		var manifest plugins.Manifest
		if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
			return err
		}
		if manifest.ID != pkg.ID || manifest.Command != pkg.Command || manifest.Protocol != plugins.ProtocolVersion {
			return fmt.Errorf("manifest does not match source index: %s", pkg.ID)
		}
		manifest.Command = command
		manifestBytes, err = json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return err
		}
		for _, name := range []string{pkg.Command, pkg.Command + ".exe"} {
			if st, e := os.Lstat(filepath.Join(dir, name)); e == nil && !st.Mode().IsRegular() {
				return fmt.Errorf("generated executable must be regular: %s/%s", pkg.ID, name)
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(dir, command), binary, 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), append(manifestBytes, '\n'), 0644); err != nil {
			return err
		}
		index.Packages[i].Command = command
	}
	readme, err := os.ReadFile("resources/plugins/README.md")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "README.md"), readme, 0644); err != nil {
		return err
	}
	indexBytes, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, plugins.BundledIndexName), append(indexBytes, '\n'), 0644); err != nil {
		return err
	}
	absolute, err := filepath.Abs(filepath.Join(out, "example-text", "sample-plugin"+suffix))
	if err != nil {
		return err
	}
	config := map[string]any{"mcpServers": map[string]any{"botsteam-examples": map[string]any{"command": absolute, "args": []string{"--mcp"}}}}
	raw, err = json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "mcp.example.json"), append(raw, '\n'), 0644)
}
func safeName(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
