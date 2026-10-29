package remotessh

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

type hello struct {
	Nonce      string `json:"nonce"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	NativePath string `json:"native_path"`
	UserID     string `json:"user_id"`
	Protocol   int    `json:"protocol"`
}
type installRequest struct {
	Asset        PiAsset `json:"asset"`
	ManifestHash string  `json:"manifest_hash"`
}

func verifyLocal(file, sha string, size int64) error {
	f, e := os.Open(file)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Size() != size {
		return errors.New("local artifact size/type mismatch")
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, size+1))
	if e != nil {
		return e
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != sha {
		return errors.New("local artifact SHA256 mismatch")
	}
	return nil
}
func uploadVerified(ctx context.Context, sf *sftp.Client, local, remote, sha string, size int64, executable bool) error {
	if e := verifyLocal(local, sha, size); e != nil {
		return e
	}
	source, e := os.Open(local)
	if e != nil {
		return e
	}
	defer source.Close()
	target, e := sf.OpenFile(remote, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if e != nil {
		return e
	}
	n, e := io.Copy(target, io.LimitReader(source, size+1))
	e = errors.Join(e, target.Close())
	if e != nil {
		return e
	}
	if n != size {
		return errors.New("SFTP upload size mismatch")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	st, e := sf.Lstat(remote)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Size() != size {
		return errors.New("SFTP readback type/size mismatch")
	}
	check, e := sf.Open(remote)
	if e != nil {
		return e
	}
	h := sha256.New()
	n, e = io.Copy(h, io.LimitReader(check, size+1))
	e = errors.Join(e, check.Close())
	if e != nil {
		return e
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != sha {
		return errors.New("SFTP local readback SHA256 mismatch")
	}
	mode := os.FileMode(0600)
	if executable {
		mode = 0700
	}
	return sf.Chmod(remote, mode)
}
func (m *Manager) install(ctx context.Context, c *connection) error {
	platform := c.profile.OS + "/" + c.profile.Arch
	asset, e := piAsset(platform)
	if e != nil {
		return e
	}
	helper, e := loadHelperAsset(m.opts.AssetsDir, platform)
	if e != nil {
		return e
	}
	piLocal := filepath.Join(m.opts.PiArchivesDir, asset.Name)
	helperLocal := filepath.Join(m.opts.AssetsDir, helper.File)
	if e = verifyLocal(piLocal, asset.SHA256, asset.Bytes); e != nil {
		return fmt.Errorf("official_pi_archive_unavailable_or_unverified: %w", e)
	}
	if e = verifyLocal(helperLocal, helper.SHA256, helper.Bytes); e != nil {
		return e
	}
	sf, e := sftp.NewClient(c.ssh, sftp.MaxPacket(32*1024))
	if e != nil {
		return fmt.Errorf("SFTP subsystem required: %w", e)
	}
	defer sf.Close()
	stop := context.AfterFunc(ctx, func() { sf.Close() })
	defer stop()
	// Bootstrap never pretends SFTP chmod proves a Windows DACL. Windows is
	// blocked before reaching here. Unix requires an existing private base.
	base := c.profile.SFTPPath
	canonical, e := sf.RealPath(base)
	if e != nil {
		return e
	}
	if canonical != base {
		return errors.New("SFTP install path is not canonical; explicit mapping required")
	}
	components := strings.Split(strings.TrimPrefix(base, "/"), "/")
	current := "/"
	for _, component := range components {
		current = path.Join(current, component)
		st, e := sf.Lstat(current)
		if e != nil {
			return fmt.Errorf("private_install_base_required: %w", e)
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("SFTP install ancestor is link/special")
		}
	}
	st, e := sf.Lstat(base)
	if e != nil {
		return e
	}
	if st.Mode().Perm()&0077 != 0 {
		return errors.New("private_install_base_required: Unix mode must exclude group/other")
	}
	raw, _ := json.Marshal(struct {
		Pi       PiAsset
		Helper   HelperAsset
		Protocol int
	}{asset, helper, ProtocolMajor})
	hash := digest(raw)
	// One deterministic release per pinned manifest. A previously consented,
	// complete release is reused after verifying the helper by SFTP readback;
	// the helper itself re-verifies the official archive before extracting.
	leaf := "release-" + hash[:32]
	native := strings.TrimSuffix(c.profile.InstallPath, "/") + "/" + leaf
	if c.profile.OS == "windows" {
		native = strings.TrimSuffix(c.profile.InstallPath, `\`) + `\` + leaf
	}
	remote := path.Join(base, leaf)
	helperRemote, piRemote := path.Join(remote, helperName(c.profile.OS)), path.Join(remote, asset.Name)
	reused := releaseReusable(ctx, sf, remote, helperRemote, piRemote, helper, asset)
	if !reused {
		plan := InstallPlan{ManifestHash: hash, Platform: platform, PiURL: PiReleaseBase + asset.Name, PiSHA256: asset.SHA256, HelperSHA256: helper.SHA256, NativePath: native, SFTPPath: remote}
		c.mu.Lock()
		c.status.Install = &plan
		c.mu.Unlock()
		m.update(c, "awaiting_install", "")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case consent := <-c.consent:
			if consent.ManifestHash != hash || consent.Platform != platform {
				return errors.New("stale installation consent")
			}
		}
		m.update(c, "installing", "")
		if _, statErr := sf.Lstat(remote); statErr == nil {
			// An incomplete or mismatched earlier attempt: never overwrite it in place.
			return fmt.Errorf("existing release %s is incomplete or does not match the pinned manifest; remove it on the host and reconnect", remote)
		}
		if e = sf.Mkdir(remote); e != nil {
			return e
		}
		if e = sf.Chmod(remote, 0700); e != nil {
			return e
		}
		// Only nonsecret artifacts are uploaded. Failures retain this private staging
		// for inspection, never recurse into a project or delete another release.
		if e = uploadVerified(ctx, sf, helperLocal, helperRemote, helper.SHA256, helper.Bytes, true); e != nil {
			return e
		}
		if e = uploadVerified(ctx, sf, piLocal, piRemote, asset.SHA256, asset.Bytes, false); e != nil {
			return e
		}
	} else {
		m.update(c, "installing", "reusing verified release")
	}
	session, e := c.ssh.NewSession()
	if e != nil {
		return e
	}
	input, e := session.StdinPipe()
	if e != nil {
		session.Close()
		return e
	}
	output, e := session.StdoutPipe()
	if e != nil {
		session.Close()
		return e
	}
	session.Stderr = io.Discard
	nonce := randomID()
	command, e := LaunchCommand(c.profile.Shell, native, "serve", nonce)
	if e != nil {
		session.Close()
		return e
	}
	if e = session.Start(command); e != nil {
		session.Close()
		return e
	}
	closeWire := func() { input.Close(); session.Close() }
	stopHandshake := context.AfterFunc(ctx, closeWire)
	if e = exchangeMagic(output, input, true); e != nil {
		stopHandshake()
		closeWire()
		return e
	}
	// The first frame binds nonce/epoch before concurrent multiplexing starts.
	e = writeFrame(input, frame{V: ProtocolMajor, Epoch: c.status.Epoch, ID: randomID(), Kind: "hello", Body: json.RawMessage(`{"nonce":"` + nonce + `"}`)})
	var first frame
	if e == nil {
		first, e = readFrame(output)
	}
	stopHandshake()
	if e != nil {
		closeWire()
		return e
	}
	var observed hello
	if e = json.Unmarshal(first.Body, &observed); e != nil {
		closeWire()
		return e
	}
	if first.Kind != "hello" || !first.Reply || first.Epoch != c.status.Epoch || observed.Nonce != nonce || observed.Protocol != ProtocolMajor || observed.OS != asset.OS || observed.Arch != asset.Arch || observed.NativePath != native {
		closeWire()
		return errors.New("native helper hello/nonce/platform/path mapping mismatch")
	}
	p := newPeer(c.ctx, output, input, c.status.Epoch, closeWire, func(ctx context.Context, f frame) (json.RawMessage, error) { return c.callback(ctx, f) }, func(f frame) error { return c.event(f) })
	c.mu.Lock()
	c.peer = p
	c.mu.Unlock()
	if e = p.call(ctx, "", "install", installRequest{Asset: asset, ManifestHash: hash}, nil); e != nil {
		p.fail(e)
		return e
	}
	go func() { <-p.done; c.ssh.Close() }()
	return nil
}

// ReadReceipt is read-only reconciliation. It NEVER stops a PID from a file or
// turns a missing receipt into confirmed cleanup; parent persists quarantine.
func (m *Manager) ReadReceipt(ctx context.Context, id, handle, nonce string, epoch uint64) (CleanupReceipt, error) {
	c, e := m.ready(id)
	if e != nil {
		return CleanupReceipt{}, e
	}
	var receipt CleanupReceipt
	e = c.peer.call(ctx, "", "receipt", struct {
		Handle string `json:"handle"`
		Nonce  string `json:"nonce"`
		Epoch  uint64 `json:"epoch"`
	}{handle, nonce, epoch}, &receipt)
	if e != nil {
		return receipt, errors.Join(ErrCleanupUnknown, e)
	}
	if receipt.RunHandle != handle || receipt.RunNonce != nonce || receipt.Epoch != epoch || receipt.Cleanup != "confirmed" || receipt.SupervisorInstance == "" || receipt.HostBootIdentity == "" || receipt.ProcessCreationIdentity == "" || receipt.At.IsZero() || receipt.At.After(time.Now().Add(time.Minute)) {
		return receipt, ErrCleanupUnknown
	}
	return receipt, nil
}

func helperName(goos string) string {
	if goos == "windows" {
		return "botsteam-remote.exe"
	}
	return "botsteam-remote"
}

// releaseReusable requires a private directory holding exactly the pinned
// helper (verified by full SFTP readback) and an official archive of the
// pinned size (the helper verifies its SHA256 before use).
func releaseReusable(ctx context.Context, sf *sftp.Client, dir, helperPath, piPath string, helper HelperAsset, asset PiAsset) bool {
	st, e := sf.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0077 != 0 {
		return false
	}
	pi, e := sf.Lstat(piPath)
	if e != nil || !pi.Mode().IsRegular() || pi.Size() != asset.Bytes {
		return false
	}
	h, e := sf.Lstat(helperPath)
	if e != nil || !h.Mode().IsRegular() || h.Size() != helper.Bytes {
		return false
	}
	f, e := sf.Open(helperPath)
	if e != nil {
		return false
	}
	defer f.Close()
	sum := sha256.New()
	n, e := io.Copy(sum, io.LimitReader(f, helper.Bytes+1))
	return e == nil && ctx.Err() == nil && n == helper.Bytes && hex.EncodeToString(sum.Sum(nil)) == helper.SHA256
}
