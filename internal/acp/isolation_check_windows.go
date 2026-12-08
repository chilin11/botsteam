package acp

import (
	"context"
	"crypto/sha512"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
	"golang.org/x/sys/windows"
)

const windowsIsolationPolicy = 1
const windowsIsolationDeadline = 30 * time.Second

type windowsIsolationPin struct {
	OS      string `json:"os"`
	Policy  int    `json:"policy"`
	Version string `json:"version"`
	Machine uint16 `json:"pe_machine"`
	SHA512  string `json:"sha512"`
}

// Initial explicit approval for the exact local amd64 build, pending §8
// real-account acceptance. A newer manifest cannot add approval entries.
var windowsIsolationPins = [...]windowsIsolationPin{
	{"windows", windowsIsolationPolicy, "1.5.25", pe.IMAGE_FILE_MACHINE_AMD64, "e1fed5a7e87a1235822a3714f898481bffa0597be98fa72bc6b1fce7e31930daf1b0d47c1d6ba949202d8853862551b3c9ab382d7c935a7af0e1d0bbc646f2e5"},
}

type windowsInstallation struct {
	record installRecord
	active windowsFileID
}

type windowsImageProof struct {
	dirs          []*os.File
	image         *os.File
	id            windowsFileID
	path          string
	unlockRuntime func()
}

func (p *windowsImageProof) close() {
	if p != nil {
		_ = p.image.Close()
		windowsCloseFiles(p.dirs)
		p.unlockRuntime()
	}
}

type windowsCheck struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type isolationControl struct {
	mu       sync.Mutex
	changing bool
	job      *windowsCheck
	install  windowsInstallation
	status   IsolationStatus
	proof    *windowsImageProof

	testPin  *windowsIsolationPin // candidate fixtures, never sourced from disk or API
	testGate func(context.Context)
}

// The caller must hold stable parents. The record handle, which denies writes
// and deletion, is kept through CreateProcess when checking launch admission.
func readWindowsInstall(dir string) (windowsInstallation, *os.File, error) {
	var generation windowsInstallation
	f, id, err := windowsOpenPath(filepath.Join(dir, "active.json"), false, windows.GENERIC_READ, windows.FILE_SHARE_READ)
	if err != nil {
		return generation, nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, 16<<10))
	if err != nil || json.Unmarshal(raw, &generation.record) != nil || !versionPattern.MatchString(generation.record.Version) {
		_ = f.Close()
		return generation, nil, ErrIsolationUnverified
	}
	generation.active = id
	return generation, f, nil
}

func (m *Manager) readWindowsGeneration() (windowsInstallation, error) {
	pins, err := windowsPinDirs(m.dir, windows.FILE_SHARE_READ)
	if err != nil {
		return windowsInstallation{}, err
	}
	defer windowsCloseFiles(pins)
	install, f, err := readWindowsInstall(m.dir)
	if f != nil {
		_ = f.Close()
	}
	return install, err
}

func (m *Manager) windowsIsolationStatus(force bool) IsolationStatus {
	c := &m.isolation
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changing {
		return isolationChecking
	}
	generation, err := m.readWindowsGeneration()
	if err != nil {
		c.reset()
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return isolationNotInstalled
		}
		return isolationFailed
	}
	if !versionAtLeast(generation.record.Version, MinWindowsIsolationVersion) {
		c.reset()
		return isolationTooOld
	}
	if c.install != generation {
		c.reset()
		c.install = generation
	}
	if c.job != nil {
		return isolationChecking
	}
	if !force && c.status.IsolationState != "" {
		return c.status
	}
	if m.installRunning() {
		return isolationChecking // installation completion triggers the check
	}
	c.reset()
	c.install = generation
	ctx, cancel := context.WithTimeout(context.Background(), windowsIsolationDeadline)
	job := &windowsCheck{cancel: cancel, done: make(chan struct{})}
	c.job = job
	go m.finishWindowsCheck(ctx, job, generation)
	return isolationChecking
}

// reset revokes approval before releasing the protected image and directories.
// Keep the cancelled job in its slot until it releases any in-flight handles.
func (c *isolationControl) reset() {
	c.status = IsolationStatus{}
	c.install = windowsInstallation{}
	c.proof.close()
	c.proof = nil
	if c.job != nil {
		c.job.cancel()
	}
}

func (m *Manager) beginIsolationChange() func() {
	c := &m.isolation
	c.mu.Lock()
	c.changing = true
	c.reset()
	job := c.job
	c.mu.Unlock()
	if job != nil {
		<-job.done // updater must not race an image handle held by the worker
	}
	return func() {
		c.mu.Lock()
		c.changing = false
		c.mu.Unlock()
	}
}

func (m *Manager) finishWindowsCheck(ctx context.Context, job *windowsCheck, generation windowsInstallation) {
	defer close(job.done)
	defer job.cancel()
	c := &m.isolation
	pin, proof, status := m.verifyWindowsImage(ctx, generation)
	c.mu.Lock()
	current, err := m.readWindowsGeneration()
	changed := c.install != generation || err != nil || current != generation
	if !changed && !c.changing && !errors.Is(ctx.Err(), context.Canceled) {
		if ctx.Err() != nil {
			proof.close()
			proof, status = nil, isolationTimeout
		}
		c.proof, c.status = proof, status
		if status == isolationChecking {
			// Another process is changing the installation. Revisit on the next
			// poll; never cache contention as an unapproved build.
			c.status = IsolationStatus{}
			c.job = nil
			c.mu.Unlock()
			return
		}
		// Diagnostic only: never read this file to decide whether to launch.
		diagnostic, _ := json.Marshal(struct {
			windowsIsolationPin
			IsolationStatus
		}{pin, status})
		_ = writeFileAtomic(filepath.Join(m.dir, "isolation-check.json"), diagnostic)
	} else {
		proof.close()
	}
	c.job = nil
	follow := !c.changing && (changed || errors.Is(ctx.Err(), context.Canceled))
	c.mu.Unlock()
	if follow {
		_ = m.windowsIsolationStatus(false)
	}
}

func (m *Manager) verifyWindowsImage(ctx context.Context, generation windowsInstallation) (windowsIsolationPin, *windowsImageProof, IsolationStatus) {
	rec := generation.record
	pin := windowsIsolationPin{OS: "windows", Policy: windowsIsolationPolicy, Version: rec.Version}
	if rec.Path != "agy.exe" || !sha512Pattern.MatchString(rec.SHA512) || rec.Bytes <= 0 || rec.Bytes > maxExecutableBytes {
		return pin, nil, isolationFailed
	}
	unlock, err := m.windowsRuntimeLock(false)
	if errors.Is(err, ErrBusy) {
		return pin, nil, isolationChecking
	}
	if err != nil {
		return pin, nil, isolationFailed
	}
	ready := false
	defer func() {
		if !ready {
			unlock()
		}
	}()
	parent := filepath.Join(m.dir, "versions", rec.Version)
	path := filepath.Join(parent, "agy.exe")
	dirs, err := windowsPinDirs(parent, windows.FILE_SHARE_READ)
	if err != nil {
		return pin, nil, isolationFailed
	}
	img, id, err := windowsOpenPath(path, false, windows.GENERIC_READ, windows.FILE_SHARE_READ)
	if err != nil {
		windowsCloseFiles(dirs)
		return pin, nil, isolationFailed
	}
	proof := &windowsImageProof{dirs: dirs, image: img, id: id, path: path, unlockRuntime: unlock}
	defer func() {
		if !ready {
			_ = img.Close()
			windowsCloseFiles(dirs)
		}
	}()
	if gate := m.isolation.testGate; gate != nil {
		gate(ctx)
	}
	st, err := img.Stat()
	if err != nil || st.Size() != rec.Bytes {
		return pin, nil, isolationFailed
	}
	pin.Machine = readWindowsMachine(img, st.Size())
	machine := map[string]uint16{"amd64": pe.IMAGE_FILE_MACHINE_AMD64, "arm64": pe.IMAGE_FILE_MACHINE_ARM64}[runtime.GOARCH]
	if machine == 0 || pin.Machine != machine {
		return pin, nil, isolationFailed
	}
	h := sha512.New()
	n, err := io.CopyBuffer(h, isolationReader{ctx, img}, make([]byte, 256<<10))
	if err != nil || n != rec.Bytes {
		return pin, nil, isolationFailed
	}
	pin.SHA512 = hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(rec.SHA512, pin.SHA512) || !m.isApprovedWindowsPin(pin) || !proof.matchesPath() {
		return pin, nil, isolationFailed
	}
	ready = true
	return pin, proof, isolationReady
}

func (m *Manager) isApprovedWindowsPin(pin windowsIsolationPin) bool {
	if fixture := m.isolation.testPin; fixture != nil && *fixture == pin {
		return true
	}
	for _, approved := range windowsIsolationPins {
		if approved == pin {
			return true
		}
	}
	return false
}

// Only the fixed-size DOS/PE headers are needed. Do not allocate or map
// attacker-controlled PE sections before verifying the file hash.
func readWindowsMachine(r io.ReaderAt, size int64) uint16 {
	var dos [64]byte
	if _, err := r.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return 0
	}
	off := int64(binary.LittleEndian.Uint32(dos[60:]))
	var head [26]byte
	if off < int64(len(dos)) || off > size-int64(len(head)) {
		return 0
	}
	if _, err := r.ReadAt(head[:], off); err != nil || string(head[:4]) != "PE\x00\x00" ||
		binary.LittleEndian.Uint16(head[20:]) < 2 || binary.LittleEndian.Uint16(head[22:])&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 ||
		binary.LittleEndian.Uint16(head[24:]) != 0x20b {
		return 0
	}
	return binary.LittleEndian.Uint16(head[4:])
}

type isolationReader struct {
	ctx context.Context
	r   io.Reader
}

func (r isolationReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (p *windowsImageProof) matchesPath() bool {
	f, id, err := windowsOpenPath(p.path, false, windows.GENERIC_READ, windows.FILE_SHARE_READ)
	if err != nil {
		return false
	}
	_ = f.Close()
	return id == p.id
}

func (m *Manager) startWindowsApproved(cmd *exec.Cmd) (*process.Supervisor, error) {
	if m.testIsolation != nil && m.testCommand != nil {
		return process.Start(cmd)
	}
	c := &m.isolation
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.proof
	if p == nil || c.changing || !strings.EqualFold(cmd.Path, p.path) {
		return nil, ErrIsolationUnverified
	}
	generation, active, err := readWindowsInstall(m.dir)
	if active != nil {
		defer active.Close()
	}
	if err != nil || generation != c.install || !p.matchesPath() {
		c.reset()
		return nil, ErrIsolationUnverified
	}
	// Keep the actual image, every parent and active record stable through
	// process creation. A Ready UI snapshot alone is never a launch permit.
	return process.Start(cmd)
}
