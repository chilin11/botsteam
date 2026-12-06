package permissions

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestConcurrentCaseClaimsBeforeAndAfterPublication(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Probe"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(root, "probe"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	aliases := err == nil
	t.Logf("volume aliases case variants: %t", aliases)
	for _, names := range [][2]string{
		{"Notes.txt", "notes.txt"},
		{"New/Deep/Notes.txt", "new/deep/notes.txt"},
		{"Parent/Middle/file.txt", "parent/Middle/file.txt"},
	} {
		t.Run(names[0], func(t *testing.T) {
			ctx := t.Context()
			b := New(time.Second, nil)
			runs := [2]Run{{RunID: "a", ProjectID: "pa"}, {RunID: "b", ProjectID: "pb"}}
			start := make(chan struct{})
			var results [2]chan error
			for i, run := range runs {
				_, done := b.Register(ctx, run)
				defer done()
				results[i] = make(chan error, 1)
				go func() {
					<-start
					results[i] <- b.BeginFile(ctx, run, "reserve", filepath.Join(root, names[i]))
				}()
			}
			close(start)
			wins, winner := 0, 0
			for i, result := range results {
				if err := <-result; err == nil {
					wins++
					winner = i
				} else if !errors.Is(err, ErrClaimed) {
					t.Fatal(err)
				}
			}
			if (aliases && wins != 1) || (!aliases && wins != 2) {
				t.Fatalf("before creation: %d owners, aliases=%t", wins, aliases)
			}
			// Publication replaces the directory entry by rename, not an in-place write.
			for i, name := range names {
				if aliases && i != winner {
					continue
				}
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path+".tmp", []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path+".tmp", path); err != nil {
					t.Fatal(err)
				}
				b.Release(runs[i], "reserve")
			}
			other := 1 - winner
			err := b.BeginFile(ctx, runs[other], "later", filepath.Join(root, names[other]))
			if (aliases && !errors.Is(err, ErrClaimed)) || (!aliases && err != nil) {
				t.Fatalf("after creation: %v, aliases=%t", err, aliases)
			}
			for i, name := range names {
				want := name
				if aliases {
					want = names[winner]
				}
				if got, err := os.ReadFile(filepath.Join(root, names[i])); err != nil || string(got) != want {
					t.Fatalf("%s: %q, %v; want %q", name, got, err, want)
				}
			}
		})
	}
}

func TestAbortedFirstCallKeepsQueuedFileClaim(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Notes.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	variant := filepath.Join(root, "notes.txt")
	if _, err := os.Stat(variant); os.IsNotExist(err) {
		variant = path // exercise the same gate on a case-sensitive volume, too
	} else if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		b := New(time.Second, nil)
		a, other := Run{RunID: "a"}, Run{RunID: "b"}
		_, endA := b.Register(ctx, a)
		defer endA()
		_, endB := b.Register(ctx, other)
		defer endB()
		if err := b.BeginFile(ctx, a, "first", path); err != nil {
			t.Fatal(err)
		}
		queued := make(chan error, 1)
		go func() { queued <- b.BeginFile(ctx, a, "second", variant) }()
		synctest.Wait()
		select {
		case err := <-queued:
			t.Fatalf("escaped same-file gate: %v", err)
		default:
		}
		b.Abort(a, "first")
		if err := <-queued; err != nil {
			t.Fatal(err)
		}
		if err := b.BeginFile(ctx, other, "contender", path); !errors.Is(err, ErrClaimed) {
			t.Fatal("queued owner lost its claim", err)
		}
		b.Abort(a, "second")
		if err := b.BeginFile(ctx, other, "retry", path); err != nil {
			t.Fatal("aborted calls retained a claim", err)
		}
	})
}
