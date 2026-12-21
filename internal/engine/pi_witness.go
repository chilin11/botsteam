package engine

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/safefile"
)

// Positions are relative to the session body: the verified CWD header may
// legitimately be rebound without changing any previously accepted input.
type piWitness struct {
	TaskID      string `json:"task_id"`
	Start       int64  `json:"start"`
	Size        int64  `json:"size"`
	Digest      string `json:"sha256"`
	InputDigest string `json:"input_sha256"`
}
type piAcceptedInput struct {
	Offset int64
	Digest string
}

func piDigest(text string) string { h := sha256.Sum256([]byte(text)); return hex.EncodeToString(h[:]) }
func (plan *sessionPlan) coldPiSession() {
	plan.kind, plan.id, plan.file, plan.marker, plan.reason = sessionFresh, core.NewID("bt"), "", sessionMarker{}, "history_missing"
}
func (plan sessionPlan) piInput(text string) piAcceptedInput {
	input := piAcceptedInput{Digest: piDigest(text)}
	if plan.file != "" {
		st, err := os.Lstat(plan.file)
		if err != nil || !st.Mode().IsRegular() {
			return piAcceptedInput{}
		}
		input.Offset = st.Size()
	}
	return input
}
func (plan sessionPlan) piHistory() (*os.File, int64, int64) {
	if plan.dir == "" || plan.id == "" || safefile.CheckPrivateDir(plan.dir) != nil {
		return nil, 0, 0
	}
	if plan.file == "" {
		entries, err := os.ReadDir(plan.dir)
		if err != nil {
			return nil, 0, 0
		}
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), "_"+plan.id+".jsonl") {
				if plan.file != "" {
					return nil, 0, 0
				}
				plan.file = filepath.Join(plan.dir, entry.Name())
			}
		}
	}
	if plan.file == "" || filepath.Dir(plan.file) != plan.dir {
		return nil, 0, 0
	}
	root, err := os.OpenRoot(plan.dir)
	if err != nil {
		return nil, 0, 0
	}
	defer root.Close()
	f, err := safefile.OpenRegular(root, filepath.Base(plan.file))
	if err != nil {
		return nil, 0, 0
	}
	header, err := bufio.NewReaderSize(f, 64<<10).ReadSlice('\n')
	var identity struct{ Type, ID, Cwd string }
	st, statErr := f.Stat()
	if err != nil || statErr != nil || json.Unmarshal(header, &identity) != nil || identity.Type != "session" || identity.ID != plan.id || !filepath.IsAbs(identity.Cwd) {
		f.Close()
		return nil, 0, 0
	}
	return f, int64(len(header)), st.Size()
}
func piEntryDigest(line []byte) string {
	var entry struct {
		Type    string
		Message struct {
			Role    string
			Content json.RawMessage
		}
	}
	if json.Unmarshal(line, &entry) != nil || entry.Type != "message" || entry.Message.Role != "user" {
		return ""
	}
	var text string
	if json.Unmarshal(entry.Message.Content, &text) != nil {
		var parts []struct{ Type, Text string }
		if json.Unmarshal(entry.Message.Content, &parts) != nil {
			return ""
		}
		for _, p := range parts {
			if p.Type == "text" {
				text += p.Text
			}
		}
	}
	if text == "" {
		return ""
	}
	return piDigest(text)
}
func piHistoryDigest(f *os.File, start, size int64) string {
	if start < 0 || size <= 0 {
		return ""
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.NewSectionReader(f, start, size)); err != nil || n != size {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
func (plan sessionPlan) witnessAccepted(taskID string, input piAcceptedInput) *piWitness {
	if input.Digest == "" {
		return nil
	}
	f, header, end := plan.piHistory()
	if f == nil {
		return nil
	}
	defer f.Close()
	offset := max(header, input.Offset)
	if offset >= end {
		return nil
	}
	reader := bufio.NewReaderSize(io.NewSectionReader(f, offset, end-offset), 64<<10)
	for offset < end {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return nil
		}
		if piEntryDigest(line) == input.Digest {
			w := &piWitness{TaskID: taskID, Start: offset - header, InputDigest: input.Digest}
			if plan.kind == sessionDelegated {
				prior := plan.marker.PiWitness
				if prior == nil || prior.TaskID != taskID || !prior.matches(f, header, offset) {
					return nil
				}
				w.Start, w.InputDigest = prior.Start, prior.InputDigest
			}
			w.Size = end - header - w.Start
			w.Digest = piHistoryDigest(f, header+w.Start, w.Size)
			if w.Digest == "" {
				return nil
			}
			return w
		}
		offset += int64(len(line))
	}
	return nil
}
func (w *piWitness) matches(f *os.File, header, end int64) bool {
	if w == nil || w.Start < 0 || w.Size <= 0 || w.Start > end-header || w.Size > end-header-w.Start || w.Digest == "" || w.InputDigest == "" {
		return false
	}
	start := header + w.Start
	if piHistoryDigest(f, start, w.Size) != w.Digest {
		return false
	}
	line, err := bufio.NewReader(io.NewSectionReader(f, start, min(w.Size, 16<<20))).ReadBytes('\n')
	return err == nil && piEntryDigest(line) == w.InputDigest
}
func (plan sessionPlan) hasPiHistory() bool {
	w := plan.marker.PiWitness
	if w == nil || w.TaskID != plan.marker.TaskID || plan.marker.SessionID != plan.id {
		return false
	}
	f, header, end := plan.piHistory()
	if f == nil {
		return false
	}
	defer f.Close()
	return w.matches(f, header, end)
}
