package remotessh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

const PiVersion = "1.4.0"
const PiSourceCommit = "4a080252f06caf63a525d7873c5d94d3c23887e0"
const PiReleaseBase = "https://github.com/earendil-works/pi/releases/download/v1.4.0/"

type PiAsset struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Format string `json:"format"`
}

// OfficialPiManifest is a fresh copy of the six fixed official release assets.
// These hashes are pinned design evidence, NOT a claim of native validation.
func OfficialPiManifest() []PiAsset {
	return []PiAsset{
		{"darwin", "arm64", "pi-darwin-arm64.tar.gz", "79d9979d76a2a5adb7c28e27e9b44629928ccd0dc9fbb6ae7217860bd5e8be5d", 31098931, "tar.gz"},
		{"darwin", "amd64", "pi-darwin-x64.tar.gz", "1bdefc9e1074c1de458ea9f2e43e6013ce49cd05326009b3de144037036585e2", 33558360, "tar.gz"},
		{"linux", "amd64", "pi-linux-x64.tar.gz", "f2e4e4329603223d03260cdb8bd5033dbdc1f73ba58ab8939db2e56546e115d2", 42645744, "tar.gz"},
		{"linux", "arm64", "pi-linux-arm64.tar.gz", "fa5829c7ef83ffeaebba015715c8306220f89b2aa8a00154efbba98dd5440156", 42745801, "tar.gz"},
		{"windows", "amd64", "pi-windows-x64.zip", "0f7256ea8bdac3af20012b94fdc1252a31cc6dc0d2f9b9eb539555d22e3e321b", 45136547, "zip"},
		{"windows", "arm64", "pi-windows-arm64.zip", "17ab17ee0e9088545c7dfa56d29490c45bd915425610b0db0cd937632f2df714", 43770747, "zip"},
	}
}
func piAsset(platform string) (PiAsset, error) {
	for _, a := range OfficialPiManifest() {
		if a.OS+"/"+a.Arch == platform {
			return a, nil
		}
	}
	return PiAsset{}, fmt.Errorf("%w: native_asset_unavailable", ErrUnsupported)
}

type HelperAsset struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}
type helperManifest struct {
	Protocol int           `json:"protocol_major"`
	Assets   []HelperAsset `json:"assets"`
}

func loadHelperAsset(dir, platform string) (HelperAsset, error) {
	f, e := os.Open(filepath.Join(dir, "manifest.json"))
	if e != nil {
		return HelperAsset{}, fmt.Errorf("%w: helper_asset_unavailable: %v", ErrUnsupported, e)
	}
	defer f.Close()
	var m helperManifest
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if e = d.Decode(&m); e != nil {
		return HelperAsset{}, e
	}
	if m.Protocol != ProtocolMajor {
		return HelperAsset{}, errors.New("helper manifest protocol mismatch")
	}
	for _, a := range m.Assets {
		if a.OS+"/"+a.Arch == platform {
			if filepath.Base(a.File) != a.File || a.Bytes <= 0 || a.Bytes > 64<<20 || len(a.SHA256) != 64 {
				return HelperAsset{}, errors.New("invalid helper manifest asset")
			}
			return a, nil
		}
	}
	return HelperAsset{}, fmt.Errorf("%w: helper_asset_unavailable", ErrUnsupported)
}

// PiArchiveAvailable reports whether the fixed official archive for platform
// exists locally with the pinned size and SHA256.
func PiArchiveAvailable(dir, platform string) bool {
	asset, e := piAsset(platform)
	return e == nil && dir != "" && verifyLocal(filepath.Join(dir, asset.Name), asset.SHA256, asset.Bytes) == nil
}

// FetchOfficialPi downloads ONLY the pinned official release asset after an
// explicit user request, bounded by its pinned size and verified before an
// atomic rename. No other URL, version or mirror is ever used.
func FetchOfficialPi(ctx context.Context, client *http.Client, dir, platform string) (PiAsset, error) {
	asset, e := piAsset(platform)
	if e != nil {
		return asset, e
	}
	if PiArchiveAvailable(dir, platform) {
		return asset, nil
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return asset, e
	}
	request, e := http.NewRequestWithContext(ctx, "GET", PiReleaseBase+asset.Name, nil)
	if e != nil {
		return asset, e
	}
	response, e := client.Do(request)
	if e != nil {
		return asset, fmt.Errorf("official Pi download failed: %w", e)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return asset, fmt.Errorf("official Pi download returned HTTP %d", response.StatusCode)
	}
	temp, e := os.CreateTemp(dir, ".download-*")
	if e != nil {
		return asset, e
	}
	name := temp.Name()
	defer os.Remove(name)
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(temp, hash), io.LimitReader(response.Body, asset.Bytes+1))
	e = errors.Join(e, temp.Sync(), temp.Close())
	if e != nil {
		return asset, e
	}
	if n != asset.Bytes || hex.EncodeToString(hash.Sum(nil)) != asset.SHA256 {
		return asset, errors.New("official Pi download size/SHA256 mismatch; discarded")
	}
	if e = os.Chmod(name, 0600); e != nil {
		return asset, e
	}
	return asset, os.Rename(name, filepath.Join(dir, asset.Name))
}
