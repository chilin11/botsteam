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

const PiVersion = "1.5.2"
const PiSourceCommit = "b4afdddf44e059c67ccf5097e5317d913521b470"
const PiReleaseBase = "https://github.com/earendil-works/pi/releases/download/v1.5.2/"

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
		{"darwin", "arm64", "pi-darwin-arm64.tar.gz", "56b5e194d485ced555667b8ba3276157a8272e9ecde9e001e428af80985bdd9b", 48068183, "tar.gz"},
		{"darwin", "amd64", "pi-darwin-x64.tar.gz", "f997a088613514ac97d913aeea7642094d84fe6d46854ff7e64e2c12e536dc50", 50580945, "tar.gz"},
		{"linux", "amd64", "pi-linux-x64.tar.gz", "811c6f2c9e7aaee252b5404252e556fb713aa209c1f7f924226aa77d4ef70cb5", 58922566, "tar.gz"},
		{"linux", "arm64", "pi-linux-arm64.tar.gz", "42805cd5615952fcbbfc9c56b04f8feb84395134952e169a6cdc8d7676975666", 58790707, "tar.gz"},
		{"windows", "amd64", "pi-windows-x64.zip", "e6adb8cb8c84eca14391ad24b363de9d2be98a89ca3ba3fdee1fa4de32b7f2e8", 61940631, "zip"},
		{"windows", "arm64", "pi-windows-arm64.zip", "e83404bc5a6003ac950683edd9b6cf499dac91ec890d8439a8c32528de534a77", 56616843, "zip"},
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
