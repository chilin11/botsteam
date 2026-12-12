package acp

import (
	"archive/zip"
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedWindowsPreviewZIP(t *testing.T) {
	fixture := []byte("fake executable")
	hash := sha512.Sum512(fixture)
	for _, tc := range []struct {
		name    string
		entries []string
		corrupt bool
	}{
		{"valid", []string{"antigravity.exe"}, false},
		{"extra", []string{"antigravity.exe", "extra"}, false},
		{"wrong entry", []string{"other.exe"}, false},
		{"wrong digest", []string{"antigravity.exe"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			for _, entry := range tc.entries {
				w, err := z.Create(entry)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write(fixture); err != nil {
					t.Fatal(err)
				}
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			want := hex.EncodeToString(hash[:])
			if tc.corrupt {
				want = "incorrect"
			}
			_, err := extractPinnedWindowsZIP(bytes.NewReader(buf.Bytes()), int64(buf.Len()), filepath.Join(t.TempDir(), "agy.exe"), want)
			if (err == nil) != (tc.name == "valid") {
				t.Fatalf("unexpected extraction result: %v", err)
			}
		})
	}
}

func TestPinnedWindowsPreviewOfficialFixture(t *testing.T) {
	path := os.Getenv("BOTSTEAM_TEST_OFFICIAL_AGY_ZIP")
	if path == "" {
		t.Skip("no official release ZIP supplied")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := extractPinnedWindowsZIP(f, st.Size(), filepath.Join(t.TempDir(), "agy.exe"), windowsCompatibleRelease.SHA512); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsInstallCatalog(t *testing.T) {
	for i, b := range windowsBuilds {
		digest, err := hex.DecodeString(b.ArchiveSHA256)
		if err != nil || len(digest) != 32 || !versionPattern.MatchString(b.Version) || !sha512Pattern.MatchString(b.SHA512) || b.SHA512 != strings.ToLower(b.SHA512) || b.OS != "windows" || b.Machine != windowsMachine("amd64") || b.Policy != windowsIsolationPolicy {
			t.Fatalf("invalid catalog entry %d", i)
		}
		if i > 0 && versionAtLeast(windowsBuilds[i-1].Version, b.Version) {
			t.Fatal("catalog not strictly ordered")
		}
		changed := b.windowsIsolationPin
		changed.SHA512 = ""
		if !approvedWindowsBuild(b.windowsIsolationPin) || approvedWindowsBuild(changed) {
			t.Fatal("approval must match the exact artifact")
		}
	}
	if !strings.Contains(windowsCompatibleRelease.URL, "/"+windowsCompatibleRelease.Version+"/") || windowsCompatibleRelease.SHA512 != windowsCompatibleBuild.SHA512 {
		t.Fatal("preview release and approval diverged")
	}
}
