package runlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"botsteam/internal/safefile"
	"unicode/utf8"
)

func fixture(t *testing.T) (*Manager, *Run, Owner) {
	t.Helper()
	m := NewManager(t.TempDir())
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	o := Owner{RunID: "run", ProjectID: "p", ConversationID: "c", EmployeeID: "bot", TaskID: "task"}
	return m, m.Register(t.Context(), o), o
}
func captured(text string) Log { c := NewCapture(nil); c.Write([]byte(text)); return c.Finish() }
func TestRunLogSummaryAndSpill(t *testing.T) {
	m, r, o := fixture(t)
	var b strings.Builder
	for i := 1; i <= 5000; i++ {
		text := "ok"
		if i == 3000 {
			text = "AssertionError: broken"
		}
		if i == 3001 {
			text = "src/界.go:17:2: error: bad"
		}
		fmt.Fprintf(&b, "%04d %-100s\n", i, text)
	}
	text := b.String()
	log := captured(text)
	if len(text) < 500<<10 || !log.Complete || !log.Truncated || log.TotalLines != 5000 || log.Bytes != len(text) || !utf8.ValidString(log.Output) {
		t.Fatal(log.Report)
	}
	for _, part := range []string{"1: 0001", "2998: 2998", "3000: 3000 AssertionError: broken", "3001: 3001 src/界.go:17:2", "3003: 3003", "5000: 5000"} {
		if strings.Count(log.Output, part) != 1 {
			t.Fatal("missing or duplicate", part)
		}
	}
	if strings.Count(log.Output, "lines omitted") != 2 {
		t.Fatal("expected a gap on each side of the merged frame")
	}
	report := r.Save("job", log)
	if !strings.HasPrefix(report.LogRef, Prefix) || !report.Complete {
		t.Fatal("no spill")
	}
	if raw, _ := json.Marshal(report); len(raw) > SummaryLimit || strings.Contains(string(raw), m.base) {
		t.Fatal(len(raw))
	}
	entry := r.files[report.LogRef]
	for name, mode := range map[string]os.FileMode{r.name: 0700, filepath.Join(r.name, entry.name): 0600} {
		path := filepath.Join(m.base, name)
		st, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != mode {
			t.Fatal(name, st.Mode())
		}
		if mode == 0700 && safefile.CheckPrivateDir(path) != nil || mode == 0600 && !safefile.PrivateRegular(path, st) {
			t.Fatal("non-private log path", name)
		}
	}
	page, err := m.ReadLines(t.Context(), o, report.LogRef, 2999, 3)
	if err != nil || !page.Truncated || page.NextOffset != 3002 || page.TotalLines != 5000 || len(page.Lines) != 3 || !strings.Contains(page.Lines[1].Text, "AssertionError") {
		t.Fatal(page, err)
	}
	page, err = m.Grep(t.Context(), o, report.LogRef, Query{Pattern: "assertionerror", IgnoreCase: true})
	if err != nil || len(page.Lines) != 1 || page.Lines[0].Line != 3000 {
		t.Fatal(page, err)
	}
	for i := range 5 {
		other := o
		*([]*string{&other.RunID, &other.ProjectID, &other.ConversationID, &other.EmployeeID, &other.TaskID}[i]) += "x"
		if _, err = m.ReadLines(t.Context(), other, report.LogRef, 1, 3); !errors.Is(err, ErrUnavailable) {
			t.Fatal("wrong owner", i)
		}
		if _, ok := m.Report(other, "job"); ok {
			t.Fatal("inherited report")
		}
	}
	for _, ref := range []string{report.LogRef + "/..", Prefix + randomID(), entry.name, "/etc/hosts"} {
		if _, err = m.ReadLines(t.Context(), o, ref, 1, 1); !errors.Is(err, ErrUnavailable) {
			t.Fatal("bad reference")
		}
	}
	if err := m.RevokeRun(o.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.base, r.name)); !os.IsNotExist(err) || m.total != 0 || r.Save("background", log).LogRef != "" || m.Register(t.Context(), o) != nil {
		t.Fatal("revocation failed")
	}
}

func TestRunLogRedaction(t *testing.T) {
	var live strings.Builder
	c := NewCapture(func(s string, _ int, _ bool) { live.WriteString(s) })
	for _, part := range []string{"safe\napi_", "key=secret-value\n", "-----BEGIN PRIVATE ", "KEY-----\nsecret-block\n-----END PRIVATE KEY-----\n", "{\n\"token\":\n\"secret-json\"\n}\n", "btlo", "g://secret-log\nend\n"} {
		c.Write([]byte(part))
	}
	log := c.Finish()
	if !log.Redacted || strings.Contains(string(log.data), "secret-") || string(log.data) != live.String() || !strings.Contains(log.Output, "end") {
		t.Fatal("unsafe or inconsistent output")
	}
	for _, text := range []string{strings.Repeat("x", commandOutputRecordLimit+1) + "\nsecret-after", "token=\nsecret-after", "{\nsecret-after"} {
		got := captured(text)
		if got.Complete || !got.Truncated || !got.Redacted || strings.Contains(got.Output, "secret-after") {
			t.Fatal("incomplete filter")
		}
	}
	for _, known := range []bool{false, true} {
		var sudo SudoCapture
		sudo.Write([]byte("before pass"))
		sudo.Write([]byte("word42 after\n"))
		got := sudo.Finish([]string{"password42"}, known)
		if !got.Redacted || got.Complete != known || strings.Contains(got.Output, "word42") || (!known && len(got.data) > 0) {
			t.Fatal("sudo leak")
		}
	}
}

func TestRunLogSpillFallback(t *testing.T) {
	m, r, _ := fixture(t)
	log := captured(strings.Repeat("普通 output\n", 1800) + "panic: here\n")
	check := func(got Report) {
		if got.Complete || got.LogRef != "" || !got.Truncated || !strings.Contains(got.Output, "panic: here") {
			t.Fatal("failed to degrade")
		}
	}
	m.write = func(*os.File, []byte) error { return syscall.ENOSPC }
	check(r.Save("full", log))
	if m.total != 0 || len(r.files) != 0 {
		t.Fatal("partial file or quota leaked")
	}
	m.total = TotalLimit
	check(r.Save("total", log))
	m.total = 0
	r.used = RunLimit
	check(r.Save("run", log))
	r.used = 0
	var c Capture
	c.summary.bytes = FileLimit
	c.Write([]byte("panic: here\n"))
	check(r.Save("file", c.Finish()))
}

func TestRunLogSymlinkAndRevokeRace(t *testing.T) {
	m, r, o := fixture(t)
	log := captured(strings.Repeat("normal line\n", 2000))
	ref := r.Save("first", log).LogRef
	if ref == "" {
		t.Fatal("no log")
	}
	name := filepath.Join(m.base, r.name, r.files[ref].name)
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(m.base, "target"), name); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadLines(t.Context(), o, ref, 1, 1); err == nil {
		t.Fatal("accepted replaced file")
	}
	active := r.Save("active", log).LogRef
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() { m.ReadLines(context.Background(), o, active, 1, 2); r.Save(fmt.Sprint(i), log) })
	}
	if err := m.RevokeRun(o.RunID); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if _, err := m.ReadLines(t.Context(), o, active, 1, 1); err == nil || m.total != 0 {
		t.Fatal("reader survived revocation")
	}
}

func TestRunLogRevokeJoinsSpillAndRetriesCleanup(t *testing.T) {
	m, r, o := fixture(t)
	log := captured(strings.Repeat("ordinary line\n", 1400))
	started, release := make(chan struct{}), make(chan struct{})
	m.write = func(f *os.File, p []byte) error { close(started); <-release; _, err := f.Write(p); return err }
	saved := make(chan Report, 1)
	go func() { saved <- r.Save("job", log) }()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	select {
	case <-started:
	case <-saved:
		t.Fatal("spill exited before writing")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for spill")
	}
	blocker := filepath.Join(m.base, r.name, "unowned")
	if err := os.WriteFile(blocker, []byte("do not delete"), 0600); err != nil {
		t.Fatal(err)
	}
	revoked := make(chan error, 1)
	go func() { revoked <- m.RevokeRun(o.RunID) }()
	for !r.revoked.Load() {
		runtime.Gosched()
	}
	if m.lookup(o) != nil {
		t.Fatal("access open while draining")
	}
	select {
	case <-revoked:
		t.Fatal("did not join spill")
	default:
	}
	unblock()
	if report := <-saved; report.LogRef != "" || report.Complete {
		t.Fatal("late pointer escaped")
	}
	if !errors.Is(<-revoked, ErrUnavailable) {
		t.Fatal("unowned file must prevent directory cleanup")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := m.RevokeRun(o.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.base, r.name)); !os.IsNotExist(err) {
		t.Fatal("retry did not remove directory")
	}
}

func TestRunLogEscapedSummaryBudgetAndErrorFamilies(t *testing.T) {
	for _, hit := range []string{"--- FAIL: unit", "FAIL\tmodule", "AssertionError", "panic: problem", "Traceback (most recent call last):", "file.go:17:2: bad", "error TS1234:", "error[E0123]:"} {
		if !failure.MatchString(hit) {
			t.Fatal("missed", hit)
		}
	}
	text := strings.Repeat("<&>界", 500) + "\n"
	log := captured(strings.Repeat(text, 10) + "error TS1234: broken\n" + strings.Repeat(text, 10))
	raw, err := json.Marshal(log.Report)
	if err != nil || len(raw) > SummaryLimit || !utf8.ValidString(log.Output) || !strings.Contains(log.Output, "error TS1234") || !strings.Contains(log.Output, "21: ") {
		t.Fatal(len(raw), err)
	}
}
