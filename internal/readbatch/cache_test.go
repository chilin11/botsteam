package readbatch

import (
	"reflect"
	"strings"
	"sync"
	"testing"
)

func key() Key {
	return Key{WorkspaceKey: WorkspaceKey{"p", "local", "root"}, BindingGen: 1, PermScope: "files", RunID: "run", SessionID: "session", ContextGen: 3, Path: "x"}
}
func window(t *testing.T, text string, rs ...Range) ItemResult {
	t.Helper()
	resp, err := Execute(Request{Files: []FileSpec{{Path: "x", Ranges: rs}}}, func(string) ([]byte, error) { return []byte(text), nil }, 0)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Items[0]
}

func TestMissingAndContext(t *testing.T) {
	c := NewCache(5)
	k := key()
	text := "1\n2\n3\n4\n5\n6"
	full := window(t, text)
	first := window(t, text, Range{2, 3}, Range{5, 5})
	first.Index = 2
	c.Record(k, first, "a")
	ids := map[string]bool{"a": true, "b": true}
	missing := c.Evaluate(k, full, ids, false)
	if missing.Status != "missing" || !reflect.DeepEqual(missing.Ranges, []TextRange{{1, 1, "1\n"}, {4, 4, "4\n"}, {6, 6, "6"}}) {
		t.Fatal(missing)
	}
	c.Record(k, missing, "b")
	got := c.Evaluate(k, full, ids, false)
	if got.Status != "unchanged" || len(got.Ranges) != 0 || got.Sources[1].Index != 2 || got.Sources[1].ToolCallID != "a" {
		t.Fatal(got)
	}
	got.Sources[1].Ranges[0][0] = 100
	if c.Evaluate(k, full, ids, false).Status != "unchanged" {
		t.Fatal("mutable cache")
	}
	if c.Evaluate(k, full, map[string]bool{"a": true}, false).Status != "missing" {
		t.Fatal("lost receipt")
	}
	if c.Evaluate(k, full, nil, false).Status != "ok" || c.Evaluate(k, full, ids, true).Status != "ok" {
		t.Fatal("compaction/force")
	}
	for _, change := range []func(*Key){func(x *Key) { x.RunID += "2" }, func(x *Key) { x.ContextGen++ }, func(x *Key) { x.Authority = "remote" }, func(x *Key) { x.RootIdentity += "2" }, func(x *Key) { x.SessionID += "2" }, func(x *Key) { x.Epoch++ }, func(x *Key) { x.BindingGen++ }, func(x *Key) { x.PermScope += "2" }, func(x *Key) { x.Project += "2" }, func(x *Key) { x.Target = "ssh" }} {
		other := k
		change(&other)
		if c.Evaluate(other, full, ids, false).Status != "ok" {
			t.Fatal(other)
		}
	}
	c.InvalidateGeneration(k.RunID, k.ContextGen)
	if c.Evaluate(k, full, ids, false).Status != "ok" {
		t.Fatal("stale generation")
	}
}

func TestDelta(t *testing.T) {
	k := key()
	c := NewCache(4)
	ids := map[string]bool{"a": true}
	prefix := strings.Repeat("0123456789\n", 100)
	old := window(t, prefix+"old\n")
	current := window(t, prefix+"new")
	c.Record(k, window(t, prefix+"old\n", Range{1, 50}), "a")
	if c.Evaluate(k, current, ids, false).Status != "ok" {
		t.Fatal("partial baseline")
	}
	c.Record(k, old, "a")
	got := c.Evaluate(k, current, ids, false)
	if got.Status != "delta" || got.OldVersion != old.Version || got.Version != current.Version || got.Diff != "--- old\n+++ new\n@@ -101,1 +101,1 @@\n-old\n+new\n\\ No newline at end of file\n" || encoded(got) >= encoded(current) {
		t.Fatal(got)
	}
	for _, item := range []ItemResult{window(t, "short"), window(t, prefix+"new", Range{1, 50}), window(t, strings.Repeat("x\n", 300))} {
		if c.Evaluate(k, item, ids, false).Status != "ok" {
			t.Fatal("unsafe delta")
		}
	}
	if c.Evaluate(k, current, nil, false).Status != "ok" || c.Evaluate(k, current, ids, true).Status != "ok" {
		t.Fatal("unconfirmed delta")
	}
}

func TestLRUAndInvalidation(t *testing.T) {
	c := NewCache(2)
	a, b, d := key(), key(), key()
	b.RunID = "b"
	d.RunID = "d"
	item := window(t, "a")
	ids := map[string]bool{"call": true}
	hit := func(k Key) bool { return c.Evaluate(k, item, ids, false).Status == "unchanged" }
	c.Record(a, item, "call")
	c.Record(b, item, "call")
	if !hit(a) {
		t.Fatal("miss")
	}
	c.Record(d, item, "call")
	if hit(b) || !hit(a) || !hit(d) {
		t.Fatal("eviction")
	}
	c.ClearRun(a.RunID)
	if hit(a) || !hit(d) {
		t.Fatal("clear")
	}
	c.Record(a, item, "call")
	c.InvalidatePath(a.WorkspaceKey, "other")
	if !hit(a) {
		t.Fatal("unrelated write")
	}
	c.InvalidatePath(a.WorkspaceKey, a.Path)
	if hit(a) || hit(d) {
		t.Fatal("write invalidation")
	}
}

func TestConcurrent(t *testing.T) {
	c := NewCache(8)
	item := window(t, "hello\n")
	ids := map[string]bool{"id": true}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			k := key()
			k.ContextGen = uint64(i % 3)
			for j := range 100 {
				c.Record(k, item, "id")
				c.Evaluate(k, item, ids, false)
				switch j % 3 {
				case 0:
					c.InvalidateGeneration(k.RunID, k.ContextGen)
				case 1:
					c.ClearRun(k.RunID)
				case 2:
					c.InvalidatePath(k.WorkspaceKey, k.Path)
				}
			}
		})
	}
	wg.Wait()
}
