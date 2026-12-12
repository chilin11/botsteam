package acp

import (
	"context"
	"crypto/sha512"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func windowsImageFixture(t *testing.T, m *Manager, version string, machine uint16) (installRecord, string) {
	t.Helper()
	data := make([]byte, 4096)
	copy(data, "MZ")
	binary.LittleEndian.PutUint32(data[60:], 64)
	copy(data[64:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(data[68:], machine)
	binary.LittleEndian.PutUint16(data[84:], 2)
	binary.LittleEndian.PutUint16(data[86:], pe.IMAGE_FILE_EXECUTABLE_IMAGE)
	binary.LittleEndian.PutUint16(data[88:], 0x20b)
	path := filepath.Join(m.dir, "versions", version, "agy.exe")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum512(data)
	return installRecord{Version: version, Path: "agy.exe", SHA512: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}, path
}

func saveWindowsInstallFixture(t *testing.T, m *Manager, rec installRecord) {
	t.Helper()
	b, _ := json.Marshal(rec)
	if err := writeFileAtomic(filepath.Join(m.dir, "active.json"), b); err != nil {
		t.Fatal(err)
	}
}

func windowsIsolationFixture(t *testing.T) (*Manager, installRecord, string) {
	t.Helper()
	m := NewManager(t.TempDir())
	t.Cleanup(func() { m.beginIsolationChange()() })
	machine := map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64}[runtime.GOARCH]
	if machine == 0 {
		t.Skip("isolated Antigravity is supported on amd64 and arm64")
	}
	rec, path := windowsImageFixture(t, m, MinWindowsIsolationVersion, machine)
	saveWindowsInstallFixture(t, m, rec)
	m.isolation.testPin = &windowsIsolationPin{"windows", windowsIsolationPolicy, rec.Version, machine, rec.SHA512}
	return m, rec, path
}

func waitWindowsIsolation(t *testing.T, m *Manager, want IsolationStatus) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := m.isolationStatus()
		if got == want {
			return
		}
		if got != isolationChecking || time.Now().After(deadline) {
			t.Fatalf("isolation = %+v; want %+v", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWindowsIsolationProofRejectsSubstitution(t *testing.T) {
	for _, tc := range []string{"same-size", "manifest-sha", "unknown-version", "unknown-architecture", "unsafe-name", "junction", "too-old"} {
		t.Run(tc, func(t *testing.T) {
			m, rec, path := windowsIsolationFixture(t)
			want := isolationFailed
			switch tc {
			case "same-size":
				want = isolationIntegrity
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				b[len(b)-1] = 1
				if err := os.WriteFile(path, b, 0600); err != nil {
					t.Fatal(err)
				}
			case "manifest-sha":
				want = isolationIntegrity
				rec.SHA512 = hex.EncodeToString(make([]byte, 64))
			case "unknown-version":
				want = isolationUnapproved
				rec, _ = windowsImageFixture(t, m, "1.5.26", m.isolation.testPin.Machine)
			case "unknown-architecture":
				want = isolationArchitecture
				rec, _ = windowsImageFixture(t, m, rec.Version, pe.IMAGE_FILE_MACHINE_UNKNOWN)
				m.isolation.testPin.Machine = pe.IMAGE_FILE_MACHINE_UNKNOWN
				m.isolation.testPin.SHA512 = rec.SHA512
			case "unsafe-name":
				rec.Path = `..\agy.exe`
			case "junction":
				target := filepath.Join(t.TempDir(), rec.Version)
				if err := os.Rename(filepath.Dir(path), target); err != nil {
					t.Fatal(err)
				}
				windowsJunction(t, filepath.Dir(path), target)
			case "too-old":
				rec.Version = "1.5.24"
				want = isolationTooOld
			}
			saveWindowsInstallFixture(t, m, rec)
			if err := writeFileAtomic(filepath.Join(m.dir, "isolation-check.json"), []byte(`{"isolation_state":"ready","ok":true}`)); err != nil {
				t.Fatal(err)
			}
			waitWindowsIsolation(t, m, want)
			if _, err := m.CreateAccount("refused"); !errors.Is(err, ErrIsolationUnverified) {
				t.Fatalf("authorized by diagnostic cache or bad candidate: %v", err)
			}
		})
	}
}

func TestWindowsIsolationSingleFlightAndImageBinding(t *testing.T) {
	m, rec, path := windowsIsolationFixture(t)
	entered := make(chan struct{}, 1)
	resume := make(chan struct{})
	var observed atomic.Int32
	m.isolation.testGate = func(ctx context.Context) {
		if observed.Add(1) == 1 {
			entered <- struct{}{}
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
	}
	if st, err := m.RecheckIsolation(); err != nil || st != isolationChecking {
		t.Fatal(st, err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("check did not start")
	}
	for range 8 {
		if st, err := m.RecheckIsolation(); err != nil || st != isolationChecking {
			t.Fatal(st, err)
		}
	}
	if observed.Load() != 1 {
		t.Fatal("checks ran concurrently")
	}
	close(resume)
	waitWindowsIsolation(t, m, isolationReady)
	if err := os.Rename(path, path+".old"); err == nil {
		t.Fatal("approved image replaceable while proof was cached")
	}
	if err := os.Rename(filepath.Dir(path), filepath.Dir(path)+".old"); err == nil {
		t.Fatal("approved image parent replaceable while proof was cached")
	}
	// Even rewriting identical metadata is a new installation record and
	// invalidates the launch permit before process.Start is called.
	saveWindowsInstallFixture(t, m, rec)
	if _, err := m.startWindowsApproved(exec.Command(path)); !errors.Is(err, ErrIsolationUnverified) {
		t.Fatalf("launch guard accepted old installation generation: %v", err)
	}
	waitWindowsIsolation(t, m, isolationReady)
	if observed.Load() != 2 {
		t.Fatalf("wanted fresh image verification after generation change, got %d", observed.Load())
	}
	m.setInstall("running", "manifest", "")
	if _, err := m.RecheckIsolation(); !errors.Is(err, ErrBusy) {
		t.Fatalf("recheck allowed during install: %v", err)
	}
	m.setInstall("done", "", "")
	if err := m.Uninstall(); err != nil {
		t.Fatal("uninstaller did not release proof handles", err)
	}
	waitWindowsIsolation(t, m, isolationNotInstalled)
}

func TestWindowsIsolationDiscardsInFlightOldGeneration(t *testing.T) {
	m, _, _ := windowsIsolationFixture(t)
	entered := make(chan struct{})
	resume := make(chan struct{})
	var calls atomic.Int32
	m.isolation.testGate = func(ctx context.Context) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
	}
	if m.isolationStatus() != isolationChecking {
		t.Fatal("expected checking")
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("check did not start")
	}
	next, _ := windowsImageFixture(t, m, "1.5.26", m.isolation.testPin.Machine)
	saveWindowsInstallFixture(t, m, next)
	close(resume)
	waitWindowsIsolation(t, m, isolationUnapproved)
	if calls.Load() != 2 {
		t.Fatal("new installation was not checked")
	}
}
