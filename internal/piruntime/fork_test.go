package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestForkSeedKeepsOnlyExactAncestryAndPriorCompaction(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "c-original")
	if err := os.Mkdir(key, 0700); err != nil {
		t.Fatal(err)
	}
	anchor := `{"role":"assistant","content":[{"type":"text","text":"anchor body"}],"timestamp":1730000000000,"stopReason":"stop","provider":"fixture","model":"m","usage":{"cost":{"total":872.1}}}`
	digest, _, valid := assistantFingerprint([]byte(anchor))
	if !valid {
		t.Fatal("missing fingerprint")
	}
	raw := []string{
		`{"type":"session","version":3,"id":"source","cwd":"/old-root","timestamp":"2026-01-01T00:00:00Z","parentSession":"/private/old"}`,
		`{"type":"message","id":"one","parentId":null,"message":{"role":"user","content":"user before"}}`,
		`{"type":"usage","id":"bill","parentId":"one","kind":"cache_warm","usage":{"cost":{"total":999}}}`,
		`{"type":"compaction","id":"earlier","parentId":"bill","firstKeptEntryId":"one","summary":"earlier compaction"}`,
		`{"type":"message","id":"anchor","parentId":"earlier","message":` + anchor + `}`,
		`{"type":"message","id":"sibling","parentId":"one","message":{"role":"user","content":"uncopied sibling"}}`,
		`{"type":"compaction","id":"later","parentId":"anchor","firstKeptEntryId":"anchor","summary":"uncopied future"}`,
	}
	path := filepath.Join(key, "history_source.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(raw, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	w := ForkWitness{Directory: "c-original", SessionID: "source", Digest: digest}
	got, err := BuildForkSeed(context.Background(), dir, w, "branch")
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "anchor body" || got.EntryID != "anchor" || got.Model.ModelID != "m" {
		t.Fatalf("bad anchor projection: %+v", got.Model)
	}
	seed := string(got.JSONL)
	if strings.Count(seed, "\n") != 4 || !strings.Contains(seed, "earlier compaction") || strings.Contains(seed, "uncopied") || strings.Contains(seed, "872.1") || strings.Contains(seed, "999") || strings.Contains(seed, "parentSession") {
		t.Fatal("seed copied unrelated or future data", seed)
	}
	lines := strings.Split(strings.TrimSpace(seed), "\n")
	var prior forkEntry
	if err = json.Unmarshal([]byte(lines[2]), &prior); err != nil || prior.Parent == nil || *prior.Parent != "one" {
		t.Fatal("dropped usage left a broken parent chain", err)
	}
	w.EntryID = "sibling"
	if _, err = BuildForkSeed(context.Background(), dir, w, "branch"); !errors.Is(err, ErrForkHistory) {
		t.Fatal("locator/digest disagreement accepted", err)
	}
	w.EntryID = ""
	raw = append(raw, `{"type":"message","id":"duplicate","parentId":"later","message":`+anchor+`}`)
	if err = os.WriteFile(path, []byte(strings.Join(raw, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = BuildForkSeed(context.Background(), dir, w, "branch"); !errors.Is(err, ErrForkHistory) {
		t.Fatal("ambiguous matching entry accepted", err)
	}
}
