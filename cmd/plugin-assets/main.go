// Command plugin-assets builds the native dual-protocol examples once.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	out := flag.String("out", "build/plugins", "output directory")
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
	command := "sample-plugin"
	if strings.TrimSpace(string(target)) == "windows" {
		command += ".exe"
	}
	temp, err := os.MkdirTemp("", "botsteam-plugin-assets-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	binary := filepath.Join(temp, command)
	cmd := exec.Command(goBin, "build", "-trimpath", "-buildvcs=false", "-o", binary, "./cmd/sample-plugin")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	bytes, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	for _, id := range []string{"example-text", "example-json"} {
		dir := filepath.Join(out, id)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		raw, err := os.ReadFile(filepath.Join("resources/plugins", id, "plugin.json"))
		if err != nil {
			return err
		}
		var manifest map[string]any
		if err := json.Unmarshal(raw, &manifest); err != nil {
			return err
		}
		manifest["command"] = command
		raw, err = json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return err
		}
		// Remove stale opposite-target executables; outputs are generated, never installed packages.
		for _, name := range []string{"sample-plugin", "sample-plugin.exe"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(dir, command), bytes, 0755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), append(raw, '\n'), 0644); err != nil {
			return err
		}
	}
	readme, err := os.ReadFile("resources/plugins/README.md")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "README.md"), readme, 0644); err != nil {
		return err
	}
	absolute, err := filepath.Abs(filepath.Join(out, "example-text", command))
	if err != nil {
		return err
	}
	config := map[string]any{"mcpServers": map[string]any{"botsteam-examples": map[string]any{"command": absolute, "args": []string{"--mcp"}}}}
	raw, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "mcp.example.json"), append(raw, '\n'), 0644)
}
