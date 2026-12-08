package acp

import (
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// pb builds protobuf wire data from (field, value) pairs: uint64 is a varint,
// string/[]byte a length-delimited field.
func pb(pairs ...any) []byte {
	var out []byte
	for i := 0; i+1 < len(pairs); i += 2 {
		field := uint64(pairs[i].(int))
		switch v := pairs[i+1].(type) {
		case int:
			out = binary.AppendUvarint(out, field<<3)
			out = binary.AppendUvarint(out, uint64(v))
		case string:
			out = binary.AppendUvarint(out, field<<3|2)
			out = binary.AppendUvarint(out, uint64(len(v)))
			out = append(out, v...)
		case []byte:
			out = binary.AppendUvarint(out, field<<3|2)
			out = binary.AppendUvarint(out, uint64(len(v)))
			out = append(out, v...)
		}
	}
	return out
}

// genRow mirrors agy's gen_metadata.data: usage plus its context-window reading.
func genRow(id string, uncached, cached, output, ctxUsed int, retry bool) []byte {
	usage := pb(1, 1535, 2, uncached, 3, output, 5, cached, 9, output/2, 10, output/2, 7, id, 11, id, 12, id)
	gen := pb(3, 1535, 4, usage, 9, pb(2, 1, 10, pb(1, ctxUsed, 4, 512000)), 19, "gemini-4-neon")
	if retry { // agy repeats the primary usage as a retry entry with the same ID
		gen = append(gen, pb(17, pb(2, usage))...)
	}
	return pb(1, gen)
}

func TestBridgeReportsAgyUsageAndContext(t *testing.T) {
	m, cfg, _, _ := fakeManager(t, true)
	if err := m.preparePrivateRuntime(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.profileDir(), acpAppDataDir, "conversations")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(dir, "sess-1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INT, step_payload BLOB, metadata BLOB);
		CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INT NOT NULL DEFAULT 0)`); err != nil {
		t.Fatal(err)
	}
	insert := func(idx int, data []byte) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO gen_metadata (idx, data) VALUES (?, ?)`, idx, data); err != nil {
			t.Fatal(err)
		}
	}
	insert(0, genRow("a", 10000, 0, 700, 10700, true))
	insert(1, genRow("b", 2000, 9000, 300, 11300, false))
	insert(2, []byte{0xff, 0xff}) // malformed rows contribute nothing

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.ConfirmStartup(ctx); err != nil {
		t.Fatal(err)
	}
	stats, err := client.GetSessionStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := piruntime.TokenCounts{Input: 12000, Output: 1000, CacheRead: 9000, Total: 22000}
	if stats.Tokens != want {
		t.Fatalf("tokens = %+v, want %+v (retry duplicate must count once)", stats.Tokens, want)
	}
	if c := stats.ContextUsage; c == nil || c.Tokens == nil || *c.Tokens != 11300 || c.ContextWindow != 512000 || c.Percent == nil {
		t.Fatalf("context = %+v", c)
	}

	// The tail row gains its final counts later, and a new generation lands.
	insert(1, genRow("b", 2000, 9000, 900, 11900, false))
	insert(3, genRow("c", 1500, 11000, 200, 13600, false))
	if stats, err = client.GetSessionStats(ctx); err != nil {
		t.Fatal(err)
	}
	want = piruntime.TokenCounts{Input: 13500, Output: 1800, CacheRead: 20000, Total: 35300}
	if stats.Tokens != want || *stats.ContextUsage.Tokens != 13600 {
		t.Fatalf("refresh = %+v %+v, want %+v", stats.Tokens, stats.ContextUsage, want)
	}
}

func TestResumedSessionWithoutRecordsStaysUnknown(t *testing.T) {
	m := NewManager(t.TempDir())
	if stats, err := (&bridge{m: m, sessionID: "fresh"}).sessionStats(); err != nil || stats.Tokens != (piruntime.TokenCounts{}) || stats.ContextUsage != nil {
		t.Fatalf("new session before any generation = %+v %v", stats, err)
	}
	if _, err := (&bridge{m: m, sessionID: "old", resumed: true}).sessionStats(); err == nil {
		t.Fatal("resumed session without records reported zero usage")
	}
	if _, err := (&bridge{m: m, sessionID: "fresh", prompted: true}).sessionStats(); err == nil {
		t.Fatal("prompted session without records reported zero usage")
	}
}

// Optional check against a copied real agy conversation database:
// BOTSTEAM_AGY_USAGE_DB=/path/copy.db go test -run TestRealAgyUsageDB -v ./internal/acp
func TestRealAgyUsageDB(t *testing.T) {
	path := os.Getenv("BOTSTEAM_AGY_USAGE_DB")
	if path == "" {
		t.Skip("set BOTSTEAM_AGY_USAGE_DB to a copied agy conversation database")
	}
	var s sessionUsage
	stats, err := s.read(path, "real")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tokens=%+v context=%+v", stats.Tokens, stats.ContextUsage)
	if stats.ContextUsage != nil {
		t.Logf("context used=%d window=%d", *stats.ContextUsage.Tokens, stats.ContextUsage.ContextWindow)
	}
}

func TestQuotaResetAndPoisonedThinking(t *testing.T) {
	msg := classify("RESOURCE_EXHAUSTED (code 429): You have exhausted your capacity on this model. Resets in 4m42s. reason:QUOTA_EXHAUSTED", false)
	if msg != "429 QUOTA_EXHAUSTED: Antigravity quota for this period is used up. Resets in 4m42s." {
		t.Fatalf("classify = %q", msg)
	}
	if got := classify(`RESOURCE_EXHAUSTED (code 429): too many requests. details:[{retryDelay:"37s"}]`, false); !strings.HasSuffix(got, "Resets in 37s.") {
		t.Fatalf("retryDelay = %q", got)
	}
	for raw, want := range map[string]bool{
		`400 messages.3.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block`: true,
		`messages.12.content.1.thinking.signature: Field required`:                              true,
		`the thinking signature looks odd`:                                                      false,
	} {
		if invalidThinkingSignature.MatchString(raw) != want {
			t.Errorf("signature match %q != %v", raw, want)
		}
	}
}

func TestSessionUsageBoundedBatchCursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "long-session.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INT, step_payload BLOB, metadata BLOB);
		CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INT NOT NULL DEFAULT 0)`); err != nil {
		t.Fatal(err)
	}
	const totalRows = 85 // > 2 batches of usageBatchRows (32)
	wantInput, wantOutput, wantCache := 0, 0, 0
	for i := 0; i < totalRows; i++ {
		if i == 17 || i == 63 {
			if _, err = db.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (?, ?)`, i, []byte{0xff, 0xff}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		in, cache, out := 100+i, 500+i, 20+(i%5)
		wantInput += in
		wantCache += cache
		wantOutput += out
		if _, err = db.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (?, ?)`, i, genRow("id-"+strconv.Itoa(i), in, cache, out, 1000+i*10, i%10 == 0)); err != nil {
			t.Fatal(err)
		}
	}
	var s sessionUsage
	stats, err := s.read(path, "long-session")
	if err != nil {
		t.Fatal(err)
	}
	want := piruntime.TokenCounts{Input: wantInput, Output: wantOutput, CacheRead: wantCache, Total: wantInput + wantOutput + wantCache}
	if stats.Tokens != want {
		t.Fatalf("initial multi-batch tokens = %+v, want %+v", stats.Tokens, want)
	}
	if stats.ContextUsage == nil || stats.ContextUsage.Tokens == nil || *stats.ContextUsage.Tokens != 1000+(totalRows-1)*10 {
		t.Fatalf("initial context = %+v", stats.ContextUsage)
	}

	// Update a row within the 4-row tail window and append 5 new generations.
	tailIdx := totalRows - 2
	oldOut := 20 + (tailIdx % 5)
	newOut := oldOut + 150
	wantOutput += 150
	if _, err = db.Exec(`INSERT OR REPLACE INTO gen_metadata (idx, data) VALUES (?, ?)`, tailIdx, genRow("id-"+strconv.Itoa(tailIdx), 100+tailIdx, 500+tailIdx, newOut, 1000+tailIdx*10, false)); err != nil {
		t.Fatal(err)
	}
	for i := totalRows; i < totalRows+5; i++ {
		in, cache, out := 200, 1000, 40
		wantInput += in
		wantCache += cache
		wantOutput += out
		if _, err = db.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (?, ?)`, i, genRow("id-"+strconv.Itoa(i), in, cache, out, 2000+i*10, false)); err != nil {
			t.Fatal(err)
		}
	}
	stats, err = s.read(path, "long-session")
	if err != nil {
		t.Fatal(err)
	}
	want = piruntime.TokenCounts{Input: wantInput, Output: wantOutput, CacheRead: wantCache, Total: wantInput + wantOutput + wantCache}
	if stats.Tokens != want {
		t.Fatalf("incremental tokens = %+v, want %+v", stats.Tokens, want)
	}
	if stats.ContextUsage == nil || stats.ContextUsage.Tokens == nil || *stats.ContextUsage.Tokens != 2000+(totalRows+4)*10 {
		t.Fatalf("incremental context = %+v", stats.ContextUsage)
	}
}
