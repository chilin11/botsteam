// Explicit, offline helper-asset generator (requires only the Go build tool).
package main

import (
	"botsteam/internal/remotessh"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func main() {
	out := flag.String("out", "resources/remote/generated", "asset output directory")
	flag.Parse()
	if e := generate(*out); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func generate(out string) error {
	if e := os.MkdirAll(out, 0755); e != nil {
		return e
	}
	assets := []remotessh.HelperAsset{}
	for _, target := range remotessh.OfficialPiManifest() {
		name := "botsteam-remote-" + target.OS + "-" + target.Arch
		if target.OS == "windows" {
			name += ".exe"
		}
		file := filepath.Join(out, name)
		// UI-only commits must not force a remote reinstall. The manifest still
		// pins the actual helper bytes, protocol, dependencies and Go toolchain.
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=", "-o", file, "./cmd/botsteam-remote")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+target.OS, "GOARCH="+target.Arch)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if e := cmd.Run(); e != nil {
			return e
		}
		b, e := os.ReadFile(file)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(b)
		assets = append(assets, remotessh.HelperAsset{OS: target.OS, Arch: target.Arch, File: name, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(b))})
	}
	manifest := struct {
		Protocol int                     `json:"protocol_major"`
		Assets   []remotessh.HelperAsset `json:"assets"`
	}{remotessh.ProtocolMajor, assets}
	b, e := json.MarshalIndent(manifest, "", "  ")
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(out, "manifest.json"), append(b, '\n'), 0644); e != nil {
		return e
	}
	release := struct {
		PiVersion string              `json:"pi_version"`
		Source    string              `json:"pi_source_commit"`
		URL       string              `json:"pi_release_base"`
		Pi        []remotessh.PiAsset `json:"official_pi"`
		Extension string              `json:"extension_sha256"`
		Protocol  int                 `json:"protocol_major"`
		Validated []string            `json:"validated_matrix_cells"`
	}{remotessh.PiVersion, remotessh.PiSourceCommit, remotessh.PiReleaseBase, remotessh.OfficialPiManifest(), remotessh.RemoteControlExtensionSHA256(), remotessh.ProtocolMajor, []string{}}
	b, e = json.MarshalIndent(release, "", "  ")
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(out, "release.json"), append(b, '\n'), 0644); e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(out, "control.ts"), remotessh.RemoteControlExtension(), 0644)
}
