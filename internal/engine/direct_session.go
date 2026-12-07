package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Pi resumes --session in the CWD stored in its JSONL header and refuses a
// removed directory. Rebind ONLY that host metadata to this run's empty CWD;
// every message/event byte, session ID and prompt-cache prefix stays untouched.
// The caller owns the chat lane until the process has closed.
func rebaseDirectorylessSession(file, root string) error {
	if file == "" {
		return nil
	}
	src, err := os.Open(file)
	if err != nil {
		return err
	}
	defer src.Close()
	reader := bufio.NewReaderSize(src, 64*1024)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return errors.New("invalid private Pi session header")
	}
	var header map[string]json.RawMessage
	if json.Unmarshal(line, &header) != nil || string(header["type"]) != `"session"` || header["cwd"] == nil {
		return errors.New("invalid private Pi session identity")
	}
	header["cwd"], _ = json.Marshal(root)
	raw, err := json.Marshal(header)
	if err != nil {
		return err
	}
	dst, err := os.CreateTemp(filepath.Dir(file), ".rebase-*")
	if err != nil {
		return err
	}
	defer os.Remove(dst.Name())
	defer dst.Close()
	if _, err = dst.Write(append(raw, '\n')); err != nil {
		return err
	}
	if _, err = io.Copy(dst, reader); err != nil {
		return err
	}
	if err = dst.Sync(); err != nil {
		return err
	}
	// Windows cannot replace a destination still held open for reading.
	if err = errors.Join(dst.Close(), src.Close()); err != nil {
		return err
	}
	return os.Rename(dst.Name(), file)
}
