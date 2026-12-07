package piruntime

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"botsteam/internal/safefile"
)

// EnsureSessionDirectory prepares a private leaf under the host-owned sessions root.
func EnsureSessionDirectory(dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	return safefile.EnsurePrivateDir(dir)
}

var ErrPrivateSessionCWD = errors.New("could not verify the private Pi session working directory")

// EnsureSessionCWD verifies the host-selected session ID, then changes only
// the header cwd when necessary. Pi's exact --session resume can use the cwd
// in the header, not merely cmd.Dir. After this succeeds, pass file as
// Config.SessionFile and cwd as Config.WorkDir (for SSH, the private LOCAL cwd).
// The caller holds the exclusive session lane and has stopped previous Pi
// processes; dir/file/id must come from the private session planner, never UI.
// See resources/pi-engine/docs/session-format.md, Session Header; JSONL entries
// after the first line, including compacted messages, are preserved bytewise.
func EnsureSessionCWD(dir, file, id, cwd string) error {
	if !validSessionID(id) || !filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd ||
		filepath.Clean(filepath.Dir(file)) != filepath.Clean(dir) || filepath.Ext(file) != ".jsonl" || dir == "" {
		return ErrPrivateSessionCWD
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return ErrPrivateSessionCWD
	}
	st, err := os.Lstat(dir)
	if err != nil || safefile.CheckPrivateDir(dir) != nil {
		return ErrPrivateSessionCWD
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	defer root.Close()
	if observed, err := root.Stat("."); err != nil || !os.SameFile(st, observed) {
		return ErrPrivateSessionCWD
	}
	base := filepath.Base(file)
	original, err := root.Lstat(base)
	if err != nil || !original.Mode().IsRegular() || (runtime.GOOS == "windows" && !safefile.PrivateRegular(file, original)) {
		return ErrPrivateSessionCWD
	}
	src, err := root.Open(base)
	if err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	defer src.Close()
	if observed, err := src.Stat(); err != nil || !os.SameFile(original, observed) {
		return ErrPrivateSessionCWD
	}
	reader := bufio.NewReaderSize(src, 64<<10)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return ErrPrivateSessionCWD
	}
	var fields map[string]json.RawMessage
	var kind, sessionID, recordedCWD string
	if json.Unmarshal(line, &fields) != nil || json.Unmarshal(fields["type"], &kind) != nil || kind != "session" ||
		json.Unmarshal(fields["id"], &sessionID) != nil || sessionID != id ||
		json.Unmarshal(fields["cwd"], &recordedCWD) != nil || !filepath.IsAbs(recordedCWD) {
		return ErrPrivateSessionCWD
	}
	verifyFile := func() error {
		actual, err := root.Lstat(base)
		if err != nil || !os.SameFile(original, actual) || original.Size() != actual.Size() || !original.ModTime().Equal(actual.ModTime()) {
			return ErrPrivateSessionCWD
		}
		return nil
	}
	if recordedCWD == cwd {
		return verifyFile()
	}
	fields["cwd"], _ = json.Marshal(cwd)
	header, err := json.Marshal(fields)
	if err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	var suffix [16]byte
	if _, err = rand.Read(suffix[:]); err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	tmp := ".session-cwd-" + hex.EncodeToString(suffix[:])
	dst, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	defer root.Remove(tmp)
	defer dst.Close()
	if _, err = dst.Write(append(header, '\n')); err == nil {
		_, err = io.Copy(dst, reader)
	}
	if err == nil {
		err = dst.Sync()
	}
	if err = errors.Join(err, dst.Close(), src.Close()); err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	if err = verifyFile(); err != nil {
		return err
	}
	if err = root.Rename(tmp, base); err != nil {
		return errors.Join(ErrPrivateSessionCWD, err)
	}
	return nil
}
