package acp

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// Official agy updater manifest and release bucket (the same source the CLI and
// T3 Code use). Nothing else is downloaded.
const manifestBase = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests"
const downloadBase = "https://storage.googleapis.com/antigravity-public/antigravity-cli/"

const maxArchiveBytes = 512 << 20
const maxExecutableBytes = 768 << 20

var versionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
var sha512Pattern = regexp.MustCompile(`^[a-fA-F0-9]{128}$`)

func platformTarget() string {
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	switch {
	case arch == "":
		return ""
	case runtime.GOOS == "darwin", runtime.GOOS == "linux", runtime.GOOS == "windows":
		return runtime.GOOS + "_" + arch
	}
	return ""
}

func executableName() string {
	if runtime.GOOS == "windows" {
		return "agy.exe"
	}
	return "antigravity"
}

// expectedAsset is the only release path accepted for this platform.
func expectedAsset() string {
	osName := map[string]string{"darwin": "mac", "linux": "linux", "windows": "windows"}[runtime.GOOS]
	cpu := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	folder := map[string]string{"darwin": "darwin", "linux": "linux", "windows": "windows"}[runtime.GOOS] + "-" + map[string]string{"amd64": "x64", "arm64": "arm"}[runtime.GOARCH]
	ext := "tar.gz"
	if runtime.GOOS == "windows" {
		ext = "exe"
	}
	return folder + "/cli_" + osName + "_" + cpu + "." + ext
}

func versionAtLeast(version, min string) bool {
	parse := func(s string) ([3]int, bool) {
		var out [3]int
		s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "v"), "agy_acp_server_")
		parts := strings.Split(s, ".")
		if len(parts) != 3 {
			return out, false
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 {
				return out, false
			}
			out[i] = n
		}
		return out, true
	}
	a, ok := parse(version)
	b, okMin := parse(min)
	if !ok || !okMin {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

type manifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA512  string `json:"sha512"`
}

func (m *Manager) setInstall(state, phase, errText string) {
	m.mu.Lock()
	m.install = &TaskState{State: state, Phase: phase, Error: errText}
	m.mu.Unlock()
}

// StartInstall downloads and verifies the latest official agy in the background.
func (m *Manager) StartInstall() error {
	m = m.root()
	m.pool.mu.Lock()
	defer m.pool.mu.Unlock()
	if m.pool.users != 0 || m.pool.cleanupPending != 0 {
		return ErrBusy
	}
	if platformTarget() == "" {
		return errors.New("Antigravity CLI has no release for this platform")
	}
	m.mu.Lock()
	if m.install != nil && m.install.State == "running" {
		m.mu.Unlock()
		return nil
	}
	m.install = &TaskState{State: "running", Phase: "manifest"}
	m.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), m.httpTimeout)
		defer cancel()
		if err := m.install1(ctx); err != nil {
			m.setInstall("failed", "", err.Error())
			return
		}
		m.setInstall("done", "", "")
		if m.host() == "windows" {
			_ = m.isolationStatus()
		}
	}()
	return nil
}

func (m *Manager) install1(ctx context.Context) error {
	client := &http.Client{Timeout: m.httpTimeout}
	compatible := m.CompatibleWindowsRuntimeVersion() != ""
	mf := windowsCompatibleRelease
	if compatible {
		mf.URL = m.pinnedURL
	} else {
		var err error
		mf, err = m.fetchManifest(ctx, client)
		if err != nil {
			return err
		}
	}
	if _, version, err := m.Executable(); err == nil && version == mf.Version && m.host() != "windows" {
		return nil // Windows can reinstall a same-version image that failed proof
	}
	closePaths, err := m.pinInstallPaths(true)
	if err != nil {
		return err
	}
	defer closePaths()
	versions := filepath.Join(m.dir, "versions")
	m.setInstall("running", "downloading", "")
	archive, err := os.CreateTemp(m.dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mf.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Antigravity download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Antigravity download returned HTTP %d", resp.StatusCode)
	}
	hash, want := sha512.New(), mf.SHA512
	if compatible {
		hash, want = sha256.New(), windowsCompatibleArchiveSHA256
	}
	n, err := io.Copy(io.MultiWriter(archive, hash), io.LimitReader(resp.Body, maxArchiveBytes+1))
	if err != nil {
		return errors.New("Antigravity download was interrupted")
	}
	if n > maxArchiveBytes {
		return errors.New("Antigravity download exceeds the size limit")
	}
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), want) {
		if compatible {
			return errors.New("Antigravity download failed SHA-256 verification")
		}
		return errors.New("Antigravity download failed SHA-512 verification")
	}
	m.setInstall("running", "extracting", "")
	staging, err := os.MkdirTemp(versions, ".staging-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	target := filepath.Join(staging, m.executableName)
	if _, err = archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var size int64
	if compatible {
		size, err = extractPinnedWindowsZIP(archive, n, target, mf.SHA512)
	} else if runtime.GOOS == "windows" {
		size, err = copyExecutable(target, archive)
	} else {
		size, err = extractSingle(archive, m.executableName, target)
	}
	if err != nil {
		return err
	}
	// Downloads can race task submission. Never replace or prune an
	// executable once any Run has acquired its account reservation.
	m.pool.mu.Lock()
	defer m.pool.mu.Unlock()
	if m.pool.users != 0 || m.pool.cleanupPending != 0 {
		return ErrBusy
	}
	localChangeDone := m.beginIsolationChange()
	defer localChangeDone()
	unlock, err := m.lockRuntimeMaintenance()
	if err != nil {
		return err
	}
	defer unlock()
	return m.publishRuntime(staging, installRecord{Version: mf.Version, Path: m.executableName, SHA512: strings.ToLower(mf.SHA512), Bytes: size})
}

// The Windows x64 preview installs the executable already on the explicit
// isolation allowlist, not today's rolling manifest. The unmodified binary
// is available directly from Google's official release and checked twice.
// Bumping it means updating Version, URL, SHA512 and the archive SHA-256
// together, after the new build passes the isolation gate.
var windowsCompatibleRelease = manifest{
	Version: "1.5.25",
	URL:     "https://github.com/google-antigravity/antigravity-cli/releases/download/1.5.25/agy_cli_windows_x64.zip",
	SHA512:  "e1fed5a7e87a1235822a3714f898481bffa0597be98fa72bc6b1fce7e31930daf1b0d47c1d6ba949202d8853862551b3c9ab382d7c935a7af0e1d0bbc646f2e5",
}

const windowsCompatibleArchiveSHA256 = "de7196fff446bd7cc853f14b31f7cb6976fd67efec94a8fc9ee16d92f7581093"

func (m *Manager) fetchManifest(ctx context.Context, client *http.Client) (manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.manifestURL+"/"+platformTarget()+".json", nil)
	if err != nil {
		return manifest{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return manifest{}, errors.New("could not reach the Antigravity release manifest")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		return manifest{}, fmt.Errorf("Antigravity release manifest returned HTTP %d", resp.StatusCode)
	}
	var mf manifest
	if json.Unmarshal(raw, &mf) != nil || !versionPattern.MatchString(mf.Version) || !sha512Pattern.MatchString(mf.SHA512) {
		return manifest{}, errors.New("Antigravity release manifest is invalid")
	}
	if !versionAtLeast(mf.Version, MinVersion) {
		return manifest{}, fmt.Errorf("Antigravity %s is older than the required %s", mf.Version, MinVersion)
	}
	rest, ok := strings.CutPrefix(mf.URL, m.downloadPrefix+mf.Version+"-")
	if !ok || !regexp.MustCompile(`^\d+/`).MatchString(rest) || regexp.MustCompile(`^\d+/`).ReplaceAllString(rest, "") != expectedAsset() {
		return manifest{}, errors.New("Antigravity release manifest points to an unexpected download")
	}
	return mf, nil
}

func extractPinnedWindowsZIP(src io.ReaderAt, size int64, target, expectedSHA512 string) (int64, error) {
	z, err := zip.NewReader(src, size)
	if err != nil || len(z.File) != 1 {
		return 0, errors.New("Antigravity archive has unexpected contents")
	}
	entry := z.File[0]
	if entry.Name != "antigravity.exe" || !entry.Mode().IsRegular() ||
		entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > maxExecutableBytes {
		return 0, errors.New("Antigravity archive has an invalid executable")
	}
	f, err := entry.Open()
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha512.New()
	n, err := copyExecutable(target, io.TeeReader(f, h))
	if err != nil {
		return 0, err
	}
	if uint64(n) != entry.UncompressedSize64 || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedSHA512) {
		return 0, errors.New("Antigravity executable failed SHA-512 verification")
	}
	return n, nil
}

func copyExecutable(target string, src io.Reader) (int64, error) {
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(src, maxExecutableBytes+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n > maxExecutableBytes {
		err = errors.New("Antigravity executable exceeds the size limit")
	}
	return n, err
}

// extractSingle accepts exactly one regular file named name and nothing else.
func extractSingle(src io.Reader, name, target string) (int64, error) {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return 0, errors.New("Antigravity archive is not gzip")
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var size int64 = -1
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, errors.New("Antigravity archive is corrupt")
		}
		if filepath.Clean(h.Name) != name || h.Typeflag != tar.TypeReg || size >= 0 {
			return 0, errors.New("Antigravity archive has unexpected contents")
		}
		if size, err = copyExecutable(target, tr); err != nil {
			return 0, err
		}
	}
	if size <= 0 {
		return 0, errors.New("Antigravity archive has no executable")
	}
	return size, nil
}

func (m *Manager) writeActiveInstall(rec installRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.dir, "active.json"), raw)
}

// Uninstall removes the managed runtime (not the sign-in or conversations).
func (m *Manager) Uninstall() error {
	m = m.root()
	m.pool.mu.Lock()
	defer m.pool.mu.Unlock()
	if m.pool.users != 0 || m.maintenanceLocked() {
		return ErrBusy
	}
	closePaths, err := m.pinInstallPaths(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closePaths()
	localChangeDone := m.beginIsolationChange()
	defer localChangeDone()
	unlock, err := m.lockRuntimeMaintenance()
	if err != nil {
		return err
	}
	defer unlock()
	return m.uninstallRuntime()
}
