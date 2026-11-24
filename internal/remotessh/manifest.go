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

const PiVersion = "1.6.0"
const PiSourceCommit = "faac585884ae2c013a6b1400f3e9e77f10b34bac"
const PiReleaseBase = "https://github.com/earendil-works/pi/releases/download/v1.6.0/"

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
		{"darwin", "arm64", "pi-darwin-arm64.tar.gz", "6429287b7ae98d726ec577815d14fd680e7c587e89ecc5153b4a145dc4adba33", 48128107, "tar.gz"},
		{"darwin", "amd64", "pi-darwin-x64.tar.gz", "5b69cd87c3b00e74cce2d1499df3b7a1ec73632f11abf64696d110f0f4dc4192", 50640053, "tar.gz"},
		{"linux", "amd64", "pi-linux-x64.tar.gz", "ef77dbe4379b3bdeb425a1e1b862fa3c915c255000dfe4965c98eee96a5765d1", 58977130, "tar.gz"},
		{"linux", "arm64", "pi-linux-arm64.tar.gz", "5404547b9739be596d50ae7142c52535899e8e7dd37a7bace9be593e0355b468", 58847610, "tar.gz"},
		{"windows", "amd64", "pi-windows-x64.zip", "f5defb6c403ee698f5b3f8886db473e55b78aac670a8ce03620a47f5f0aec57c", 61995847, "zip"},
		{"windows", "arm64", "pi-windows-arm64.zip", "56433d392e1baecf9f1692785a3bf171c125b415a29dd36097d02baca98bc9eb", 56672454, "zip"},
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
