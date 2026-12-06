package remotessh

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// HelperTarget is one OS/architecture the helper is cross-compiled for.
type HelperTarget struct{ OS, Arch string }

// HelperTargets is a fresh copy of the platforms cmd/remote-assets builds.
// Building a target is not a claim that it was validated end to end.
func HelperTargets() []HelperTarget {
	return []HelperTarget{{"darwin", "arm64"}, {"darwin", "amd64"}, {"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}}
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
