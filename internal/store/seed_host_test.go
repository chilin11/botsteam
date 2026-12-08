package store

import (
	"path/filepath"
	"runtime"
	"testing"
)

// A database created by an earlier release holds the macOS seed memory and,
// because snapshotLegacyMemories ran on every start, its revision-1 snapshot.
// Upgrading on a non-macOS host must retire it without failing startup.
func TestRetireMacHostSeedUpgradesLegacyDatabase(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("the macOS seed is kept on macOS")
	}
	for _, tc := range []struct {
		name         string
		withSnapshot bool
	}{{"existing baseline snapshot", true}, {"no baseline snapshot", false}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "legacy.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			historySQL(t, s, `INSERT INTO memories(id,employee_id,project_id,scope,kind,title,content,verification,revision,created_at,updated_at,evidence,source)
				VALUES(?,'','','global','env_profile',?,?,'validated',1,'2026-12-07 06:37:59+00:00','2026-12-07 06:37:59+00:00','user supplied project defaults','seed')`,
				legacyMacSeedID, legacyMacSeedTitle, legacyMacSeedText)
			const original = `{"original":true}`
			if tc.withSnapshot {
				historySQL(t, s, `INSERT INTO memory_revisions VALUES(?,1,?)`, legacyMacSeedID, original)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}

			// Two starts: the upgrade itself, then an ordinary restart.
			for start := 1; start <= 2; start++ {
				if s, err = Open(path); err != nil {
					t.Fatalf("start %d after upgrade: %v", start, err)
				}
				if start == 1 {
					if err = s.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Cleanup(func() { s.Close() })

			var verification string
			var revision int
			if err = s.db.QueryRow(`SELECT verification,revision FROM memories WHERE id=?`, legacyMacSeedID).Scan(&verification, &revision); err != nil {
				t.Fatal(err)
			}
			if verification != "stale" || revision != 2 {
				t.Fatalf("seed memory = %s rev %d, want stale rev 2", verification, revision)
			}
			var revisions int
			if err = s.db.QueryRow(`SELECT count(*) FROM memory_revisions WHERE memory_id=?`, legacyMacSeedID).Scan(&revisions); err != nil {
				t.Fatal(err)
			}
			if revisions != 2 {
				t.Fatalf("snapshots = %d, want revisions 1 and 2", revisions)
			}
			var first string
			if err = s.db.QueryRow(`SELECT snapshot_json FROM memory_revisions WHERE memory_id=? AND revision=1`, legacyMacSeedID).Scan(&first); err != nil {
				t.Fatal(err)
			}
			if tc.withSnapshot && first != original {
				t.Fatalf("existing revision-1 snapshot was replaced: %s", first)
			}
		})
	}
}
