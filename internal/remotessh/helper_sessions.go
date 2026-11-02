package remotessh

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// privateSessionArgs proves the exact selected history exists before Pi or any
// model request starts. A nonempty directory is not evidence of that history.
func privateSessionArgs(private string, req StartRequest, root string) ([]string, error) {
	sessions := filepath.Join(private, "sessions")
	for _, dir := range []string{sessions, filepath.Join(sessions, req.SessionKey)} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		if err := checkPrivate(dir, true); err != nil {
			return nil, err
		}
	}
	history := filepath.Join(sessions, req.SessionKey)
	entries, err := os.ReadDir(history)
	if err != nil {
		return nil, err
	}
	selected := ""
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), "_"+req.SessionID+".jsonl") {
			continue
		}
		if !entry.Type().IsRegular() || selected != "" {
			return nil, errors.New("remote session history is ambiguous or not a regular file")
		}
		selected = entry.Name()
	}
	if !req.SessionMustExist {
		if selected != "" {
			return nil, errors.New("fresh remote session already exists; refusing implicit history reuse")
		}
		return []string{"--session-dir", history, "--session-id", req.SessionID}, nil
	}
	if selected == "" {
		return nil, errors.New("remote session history unavailable; reconnect or start a new task, no empty-history resume")
	}
	// The parent is helper-private. OpenRoot also prevents a swapped link from
	// selecting a history outside it; an exact --session avoids Pi's ID search.
	dir, err := os.OpenRoot(history)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := dir.Open(selected)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("remote session history is not a regular file")
	}
	scanner := bufio.NewScanner(io.LimitReader(f, 1024*1024))
	scanner.Buffer(make([]byte, 4096), 512*1024)
	var header struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		CWD  string `json:"cwd"`
	}
	if !scanner.Scan() || len(scanner.Bytes()) > 16*1024 || json.Unmarshal(scanner.Bytes(), &header) != nil || header.Type != "session" || header.ID != req.SessionID || filepath.Clean(header.CWD) != filepath.Clean(root) {
		return nil, errors.New("remote session header does not match selected identity and workspace")
	}
	for scanner.Scan() {
		var entry struct {
			Type    string `json:"type"`
			Message struct {
				Role string `json:"role"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &entry) != nil {
			return nil, errors.New("remote session history is malformed")
		}
		if entry.Type == "message" && entry.Message.Role == "user" {
			return []string{"--session-dir", history, "--session", filepath.Join(history, selected)}, nil
		}
	}
	return nil, errors.New("remote session has no confirmed user history; refusing empty-history resume")
}
