package piruntime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"botsteam/internal/core"
)

const maxForkHistory = 64 << 20
const maxForkEntry = 16 << 20

var ErrForkHistory = errors.New("exact Pi message history is unavailable")

// ForkWitness identifies the original assistant message and host-owned session.
// The event precedes Pi's append, so its canonical fingerprint is resolved to an
// entry ID only after the Run has settled. No raw prompt or response is stored here.
type ForkWitness struct {
	SessionID string `json:"session_id"`
	Directory string `json:"directory"`
	Digest    string `json:"digest"`
	EntryID   string `json:"entry_id,omitempty"`
}

func (c *Client) ForkWitness(sessionRoot string, raw []byte) (ForkWitness, bool) {
	if sessionRoot == "" || c.cfg.TransportFactory != nil || !validSessionID(c.cfg.SessionID) {
		return ForkWitness{}, false
	}
	rel, err := filepath.Rel(sessionRoot, c.cfg.SessionDir)
	if err != nil || !safeForkComponent(rel) {
		return ForkWitness{}, false
	}
	var event struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return ForkWitness{}, false
	}
	digest, _, ok := assistantFingerprint(event.Message)
	return ForkWitness{SessionID: c.cfg.SessionID, Directory: rel, Digest: digest}, ok
}

func safeForkComponent(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func assistantFingerprint(raw []byte) (string, string, bool) {
	if len(raw) == 0 || len(raw) > maxForkEntry {
		return "", "", false
	}
	var shape struct {
		Role      string                        `json:"role"`
		Stop      string                        `json:"stopReason"`
		Timestamp int64                         `json:"timestamp"`
		Content   []struct{ Type, Text string } `json:"content"`
	}
	if json.Unmarshal(raw, &shape) != nil || shape.Role != "assistant" || shape.Timestamp <= 0 || (shape.Stop != "stop" && shape.Stop != "toolUse") {
		return "", "", false
	}
	var body strings.Builder
	for _, block := range shape.Content {
		if block.Type == "text" {
			body.WriteString(block.Text)
		}
	}
	if strings.TrimSpace(body.String()) == "" {
		return "", "", false
	}
	// Canonicalize objects without coercing numbers. Usage isn't message identity
	// and is deliberately excluded from the branch copy.
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var msg map[string]any
	if d.Decode(&msg) != nil {
		return "", "", false
	}
	delete(msg, "usage")
	encoded, err := json.Marshal(msg)
	if err != nil {
		return "", "", false
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), body.String(), true
}

type forkEntry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Parent    *string         `json:"parentId"`
	Message   json.RawMessage `json:"message"`
	FirstKept string          `json:"firstKeptEntryId"`
	Target    string          `json:"targetId"`
}

type ForkSeed struct {
	JSONL   []byte
	EntryID string
	Body    string
	Model   core.ModelSelection
}

// BuildForkSeed is the isolated ancestor-chain equivalent of Pi v1.8.0
// ctx.fork(entryId,{position:"at"}). It never opens the source for writing,
// follows only parentId links, and leaves both unrelated branches and every
// descendant (including subsequent compactions) out of the result.
func BuildForkSeed(ctx context.Context, sessionRoot string, witness ForkWitness, newID string) (ForkSeed, error) {
	if !safeForkComponent(witness.Directory) || !validSessionID(witness.SessionID) || !validSessionID(newID) || len(witness.Digest) != 64 || newID == witness.SessionID {
		return ForkSeed{}, ErrForkHistory
	}
	root, err := os.OpenRoot(sessionRoot)
	if err != nil {
		return ForkSeed{}, ErrForkHistory
	}
	defer root.Close()
	di, err := root.Lstat(witness.Directory)
	if err != nil || !di.IsDir() || di.Mode()&os.ModeSymlink != 0 {
		return ForkSeed{}, ErrForkHistory
	}
	dir, err := root.OpenRoot(witness.Directory)
	if err != nil {
		return ForkSeed{}, ErrForkHistory
	}
	defer dir.Close()
	fd, err := dir.Open(".")
	if err != nil {
		return ForkSeed{}, ErrForkHistory
	}
	names, listErr := fd.Readdirnames(1025)
	fd.Close()
	if len(names) > 1024 || (listErr != nil && !errors.Is(listErr, io.EOF)) {
		return ForkSeed{}, ErrForkHistory
	}
	var result ForkSeed
	for _, name := range names {
		if !strings.HasSuffix(name, "_"+witness.SessionID+".jsonl") {
			continue
		}
		before, err := dir.Lstat(name)
		if err != nil || !before.Mode().IsRegular() || before.Size() > maxForkHistory {
			return ForkSeed{}, ErrForkHistory
		}
		f, err := dir.Open(name)
		if err != nil {
			return ForkSeed{}, ErrForkHistory
		}
		now, statErr := f.Stat()
		if statErr != nil || !os.SameFile(before, now) {
			f.Close()
			return ForkSeed{}, ErrForkHistory
		}
		next, err := parseForkHistory(ctx, f, witness, newID)
		after, statErr := f.Stat()
		f.Close()
		if statErr != nil || after.Size() != now.Size() || !after.ModTime().Equal(now.ModTime()) {
			return ForkSeed{}, ErrForkHistory
		}
		if err != nil {
			if ctx.Err() != nil {
				return ForkSeed{}, ctx.Err()
			}
			return ForkSeed{}, ErrForkHistory
		}
		if next.EntryID != "" {
			if result.EntryID != "" {
				return ForkSeed{}, ErrForkHistory
			}
			result = next
		}
	}
	if result.EntryID == "" {
		return ForkSeed{}, ErrForkHistory
	}
	return result, nil
}

func parseForkHistory(ctx context.Context, r io.Reader, witness ForkWitness, newID string) (ForkSeed, error) {
	sc := bufio.NewScanner(io.LimitReader(r, maxForkHistory+1))
	sc.Buffer(make([]byte, 64<<10), maxForkEntry)
	if !sc.Scan() {
		return ForkSeed{}, ErrForkHistory
	}
	var header struct {
		Type, ID, CWD, Timestamp string
		Version                  int
	}
	if json.Unmarshal(sc.Bytes(), &header) != nil || header.Type != "session" || header.ID != witness.SessionID || header.Version != 3 || header.CWD == "" || header.Timestamp == "" {
		return ForkSeed{}, ErrForkHistory
	}
	outHeader, err := json.Marshal(map[string]any{"type": "session", "id": newID, "version": 3, "cwd": header.CWD, "timestamp": header.Timestamp})
	if err != nil {
		return ForkSeed{}, err
	}
	type stored struct {
		forkEntry
		data []byte
	}
	entries := map[string]stored{}
	var anchor, body string
	size := len(sc.Bytes()) + 1
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return ForkSeed{}, err
		}
		size += len(sc.Bytes()) + 1
		if len(entries) >= 200000 || size > maxForkHistory {
			return ForkSeed{}, ErrForkHistory
		}
		var entry forkEntry
		if json.Unmarshal(sc.Bytes(), &entry) != nil || !safeForkComponent(entry.ID) || entry.Type == "" {
			return ForkSeed{}, ErrForkHistory
		}
		if entry.Parent != nil {
			if _, ok := entries[*entry.Parent]; !ok {
				return ForkSeed{}, ErrForkHistory
			}
		}
		if _, ok := entries[entry.ID]; ok {
			return ForkSeed{}, ErrForkHistory
		}
		if entry.Type == "message" && (witness.EntryID == "" || witness.EntryID == entry.ID) {
			if digest, text, ok := assistantFingerprint(entry.Message); ok && digest == witness.Digest {
				if anchor != "" {
					return ForkSeed{}, ErrForkHistory
				}
				anchor, body = entry.ID, text
			}
		}
		entries[entry.ID] = stored{entry, bytes.Clone(sc.Bytes())}
	}
	if sc.Err() != nil {
		return ForkSeed{}, ErrForkHistory
	}
	if anchor == "" {
		return ForkSeed{}, nil
	}
	chain := []stored{}
	for id := anchor; id != ""; {
		ent := entries[id]
		chain = append(chain, ent)
		if ent.Parent == nil {
			break
		}
		id = *ent.Parent
	}
	var b bytes.Buffer
	b.Write(outHeader)
	b.WriteByte('\n')
	seen := map[string]bool{}
	var previous any
	for i := len(chain) - 1; i >= 0; i-- {
		ent := chain[i]
		if ent.Type == "usage" {
			continue
		} // not part of model context
		if ent.Type == "compaction" && ent.FirstKept != ent.ID && !seen[ent.FirstKept] || ent.Type == "context_edit" && !seen[ent.Target] {
			return ForkSeed{}, ErrForkHistory
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(ent.data, &fields) != nil {
			return ForkSeed{}, ErrForkHistory
		}
		fields["parentId"], _ = json.Marshal(previous)
		delete(fields, "usage") // compaction/summary fee receipts are not history
		if ent.Type == "message" {
			var msg map[string]json.RawMessage
			if json.Unmarshal(ent.Message, &msg) != nil || msg == nil {
				return ForkSeed{}, ErrForkHistory
			}
			if string(msg["role"]) == `"assistant"` {
				// Shape expected by Pi/SDK; never carry original billed usage.
				msg["usage"] = json.RawMessage(`{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}`)
				fields["message"], _ = json.Marshal(msg)
			}
		}
		encoded, err := json.Marshal(fields)
		if err != nil || len(encoded) > maxForkEntry || b.Len()+len(encoded)+1 > maxForkHistory {
			return ForkSeed{}, fmt.Errorf("%w: seed exceeds bound", ErrForkHistory)
		}
		b.Write(encoded)
		b.WriteByte('\n')
		previous = ent.ID
		seen[ent.ID] = true
	}
	var model struct{ Provider, Model, ThinkingLevel string }
	_ = json.Unmarshal(entries[anchor].Message, &model)
	return ForkSeed{JSONL: b.Bytes(), EntryID: anchor, Body: body, Model: core.ModelSelection{ProviderID: model.Provider, ModelID: model.Model, ThinkingLevel: model.ThinkingLevel}}, nil
}
