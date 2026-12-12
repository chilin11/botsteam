package acp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsInstallRejectsJunctionBeforeStaging(t *testing.T) {
	m := NewManager(t.TempDir())
	if err := os.Mkdir(m.dir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	keep := filepath.Join(outside, "other-application")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	versions := filepath.Join(m.dir, "versions")
	windowsJunction(t, versions, outside)
	if closePaths, err := m.pinInstallPaths(true); err == nil {
		closePaths()
		t.Fatal("installer can stage through a directory junction")
	}
	saveWindowsInstallFixture(t, m, installRecord{Version: "1.5.25", Path: "agy.exe"})
	if err := m.Uninstall(); err == nil {
		t.Fatal("uninstall accepted a directory junction")
	}
	if _, err := os.Stat(filepath.Join(m.dir, "active.json")); err != nil {
		t.Fatal("uninstall changed active metadata despite unsafe parent", err)
	}
	if got, err := os.ReadFile(keep); err != nil || string(got) != "keep" {
		t.Fatalf("target changed: %q %v", got, err)
	}
}

func TestWindowsInstallMaintenanceKeepsAnotherManagersActiveRecord(t *testing.T) {
	m, _, _ := windowsIsolationFixture(t)
	waitWindowsIsolation(t, m, isolationReady)
	second := NewManager(filepath.Dir(m.dir))
	path := filepath.Join(m.dir, "active.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Uninstall(); !errors.Is(err, ErrBusy) {
		t.Fatalf("uninstall with another approved image: %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("losing maintenance election changed active metadata", err)
	}
	if end := m.beginIsolationChange(); end != nil {
		defer end()
	}
	if err := second.Uninstall(); err != nil {
		t.Fatal("uninstall with no other proof: ", err)
	}
}

func TestWindowsInstallDoesNotPruneUnownedVersionDirectories(t *testing.T) {
	m, _, path := windowsIsolationFixture(t)
	unowned := filepath.Join(m.dir, "versions", "9.9.9")
	if err := os.Mkdir(unowned, 0700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(unowned, "not-agy")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installed exe left behind: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unowned version directory was pruned: %v", err)
	}
}

func TestWindowsInstallPreservesVerifiedRuntime(t *testing.T) {
	for _, mode := range []string{"unapproved", "same-version-repack", "corrupt", "repair"} {
		t.Run(mode, func(t *testing.T) {
			m, prev, path := windowsIsolationFixture(t)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			staging, err := os.MkdirTemp(filepath.Dir(filepath.Dir(path)), ".staging-*")
			if err != nil {
				t.Fatal(err)
			}
			next := prev
			data := bytes.Clone(before)
			switch mode {
			case "unapproved":
				next.Version = "99.1.2"
			case "same-version-repack":
				next.SHA512 = "different"
			case "corrupt":
				data[len(data)-1] ^= 1
			}
			if err = os.WriteFile(filepath.Join(staging, prev.Path), data, 0600); err != nil {
				t.Fatal(err)
			}
			preflight := m.preflightRuntime(manifest{Version: next.Version, SHA512: next.SHA512})
			if (mode == "unapproved" || mode == "same-version-repack") != errors.Is(preflight, errIsolationDowngrade) {
				t.Fatalf("unexpected preflight: %v", preflight)
			}
			err = m.publishRuntime(staging, next)
			if mode == "repair" && err != nil {
				t.Fatal(err)
			}
			if mode == "corrupt" && (err == nil || errors.Is(err, errIsolationDowngrade)) {
				t.Fatalf("corruption not caught during publish: %v", err)
			}
			if (mode == "unapproved" || mode == "same-version-repack") && !errors.Is(err, errIsolationDowngrade) {
				t.Fatalf("not protected: %v", err)
			}
			if active, err := m.windowsPreviousInstall(); err != nil || active != prev {
				t.Fatalf("active record changed: %+v %v", active, err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, before) {
				t.Fatalf("previous image lost: %v", err)
			}
			waitWindowsIsolation(t, m, isolationReady)
		})
	}
}

// This opt-in check runs only on a disposable hosted Windows runner. It never
// opens a conversation, submits a prompt, or writes to the approval catalog.
func TestWindowsCandidateHandshake(t *testing.T) {
	if os.Getenv("BOTSTEAM_WINDOWS_CANDIDATE") != "1" {
		t.Skip("hosted Windows candidate check only")
	}
	if os.Getenv("BOTSTEAM_RUNNER_KIND") != "github-hosted" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("requires an ephemeral GitHub-hosted runner")
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, t.TempDir())
	}
	m := NewManager(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	if err := m.install1(ctx); err != nil {
		t.Fatal(err)
	}
	rec, err := m.windowsPreviousInstall()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("official candidate %s, exe SHA512 %s", rec.Version, rec.SHA512)
	p, err := m.start(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.stop(); err != nil {
		t.Fatal(err)
	}
	if !p.appendPrompt || !p.resume {
		t.Fatalf("ACP capabilities missing: append=%t resume=%t", p.appendPrompt, p.resume)
	}
	approved, _ := m.windowsUpdatePolicy(rec, rec)
	summary := fmt.Sprintf("### Windows ACP %s\n\n- SHA-512: `%s`\n- ACP initialize, systemPrompt.append, resume: advertised\n- Listed for separate accounts: %t\n- Not tested: signed-in sessions and account separation. No automatic approval.\n", rec.Version, rec.SHA512, approved)
	if err := os.WriteFile(os.Getenv("GITHUB_STEP_SUMMARY"), []byte(summary), 0600); err != nil {
		t.Fatal(err)
	}
}
