package verification

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func inputs() Inputs {
	return Inputs{Identity: "root:host:generation", Command: "go test ./...", CWD: ".", Toolchain: "go-1.27", Environment: map[string]string{"GOOS": "linux", "TOKEN": "private-secret"}, ClosedInputs: true, Deterministic: true, Offline: true, WriteEpoch: "1"}
}
func receipt() Evidence {
	zero := 0
	now := time.Now()
	return Evidence{ID: "id", ProjectID: "p", TaskID: "t", RunID: "r", HandoffRevision: 1, CallID: "call", StartedAt: now, FinishedAt: now.Add(time.Second), ExitCode: &zero, CleanupConfirmed: true}
}

var authorized = RequiredScope{"p", "t", "r", 1}

func check(t *testing.T, e Evidence, s Snapshot, scope RequiredScope, want string) {
	t.Helper()
	ok, why := Match(e, s, scope)
	if ok != (want == "") || why != want {
		t.Fatalf("got %v/%q want %q", ok, why, want)
	}
}
func tempRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}
func write(t *testing.T, root, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func sample(t *testing.T, root string) Snapshot {
	t.Helper()
	s, err := Sample(t.Context(), root, inputs())
	if err != nil {
		t.Fatalf("sample: %v %v", err, s.InvalidationReason)
	}
	return s
}
func TestVerificationTree(t *testing.T) {
	root := tempRoot(t)
	write(t, root, "a.go", "abc")
	write(t, root, "go.sum", "mod")
	write(t, root, "a_test.go", "abc")
	before := sample(t, root)
	e := Finalize(receipt(), before, sample(t, root))
	check(t, e, before, authorized, "")
	st, err := os.Stat(filepath.Join(root, "a.go"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.go", "def")
	if err = os.Chtimes(filepath.Join(root, "a.go"), st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	after := sample(t, root)
	check(t, e, after, authorized, "scope_changed")
	check(t, Finalize(receipt(), before, after), before, authorized, "concurrent_change")
	write(t, root, "a.go", "abc")
	check(t, e, sample(t, root), authorized, "")
	write(t, root, "new.fixture", "content")
	check(t, e, sample(t, root), authorized, "scope_changed")
	if err = os.Remove(filepath.Join(root, "new.fixture")); err != nil {
		t.Fatal(err)
	}
	write(t, root, "go.sum", "new")
	check(t, e, sample(t, root), authorized, "dependencies_changed")
	write(t, root, "go.sum", "mod")
	if err = os.Remove(filepath.Join(root, "a_test.go")); err != nil {
		t.Fatal(err)
	}
	check(t, e, sample(t, root), authorized, "scope_changed")
}
func BenchmarkCommandReceiptInputs(b *testing.B) {
	root, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	body := []byte(strings.Repeat("x", 4096))
	for i := range 256 {
		if err := os.WriteFile(filepath.Join(root, strconv.Itoa(i)+".go"), body, 0600); err != nil {
			b.Fatal(err)
		}
	}
	in := inputs()
	in.ClosedInputs, in.Offline, in.Deterministic = false, false, false
	b.Run("TreeBeforeAndAfter", func(b *testing.B) {
		for b.Loop() {
			for range 2 {
				s, err := Sample(b.Context(), root, in)
				if err != nil || s.InvalidationReason != "external_state" {
					b.Fatal(err, s.InvalidationReason)
				}
			}
		}
	})
	b.Run("ProcessOnly", func(b *testing.B) {
		for b.Loop() {
			if s := ProcessSnapshot(root, in.Identity, in.Command); s.InvalidationReason != "external_state" {
				b.Fatal(s)
			}
		}
	})
}

func TestProcessSnapshotCannotSubstituteForTrustedInputs(t *testing.T) {
	root := tempRoot(t)
	in := inputs()
	current := sample(t, root)
	status := ProcessSnapshot(root, in.Identity, in.Command)
	if status.WorkspaceIdentity != current.WorkspaceIdentity || status.CommandDigest != current.CommandDigest || complete(status) || status.ScopeDigest != "" || status.InputDigest != "" || status.WriteEpoch != "" {
		t.Fatal(status)
	}
	for _, tc := range []struct {
		code    int
		cleanup bool
		reason  string
	}{
		{0, true, "external_state"}, {1, true, "process_failed"}, {0, false, "cleanup_unconfirmed"},
	} {
		e := receipt()
		e.ExitCode, e.CleanupConfirmed = &tc.code, tc.cleanup
		e = Finalize(e, status, Snapshot{})
		if !e.Valid() || e.Reusable || e.Outcome != RecheckRequired || e.VerdictSource != ProcessStatusOnly || e.PostInputDigest != "" {
			t.Fatal(e)
		}
		check(t, e, current, authorized, tc.reason)
	}
	check(t, Finalize(receipt(), current, current), status, authorized, "external_state")
}

func TestVerificationTrust(t *testing.T) {
	fingerprint := func(in Inputs) Snapshot { return Fingerprint(in, Digest("tree"), Digest("lock")) }
	s := fingerprint(inputs())
	e := Finalize(receipt(), s, s)
	if e.Outcome != ProcessExited || e.VerdictSource != ProcessStatusOnly || !e.Valid() {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		why    string
		change func(*Inputs)
	}{
		{"command_changed", func(i *Inputs) { i.Command += " -race" }}, {"command_changed", func(i *Inputs) { i.CWD = "src" }},
		{"environment_changed", func(i *Inputs) { i.Environment["GOOS"] = "windows" }}, {"environment_changed", func(i *Inputs) { i.Toolchain = "other" }},
		{"workspace_changed", func(i *Inputs) { i.Identity = "ssh:other" }}, {"input_changed", func(i *Inputs) { i.StdinDigest = Digest("stdin") }},
		{"dependencies_changed", func(i *Inputs) { i.ExternalDependencies = Digest("modules") }}, {"incomplete_inputs", func(i *Inputs) { i.ClosedInputs = false }},
		{"external_state", func(i *Inputs) { i.Deterministic = false }}, {"external_state", func(i *Inputs) { i.Offline = false }},
		{"unsafe_path", func(i *Inputs) { i.CWD = "../" }}, {"writes_untracked", func(i *Inputs) { i.WriteEpoch = "" }},
		{"", func(i *Inputs) { i.Environment["TOKEN"] = "changed" }},
	} {
		in := inputs()
		tc.change(&in)
		current := fingerprint(in)
		check(t, e, current, authorized, tc.why)
		if current.InvalidationReason != "" {
			check(t, Finalize(receipt(), current, current), s, authorized, tc.why)
		}
	}
	after := s
	after.WriteEpoch = "2"
	check(t, Finalize(receipt(), s, after), s, authorized, "concurrent_change")
	check(t, e, s, RequiredScope{"other", "t", "r", 1}, "task_not_authorized")
	check(t, e, s, RequiredScope{"p", "other", "r", 1}, "task_not_authorized")
	check(t, e, s, RequiredScope{"p", "t", "x", 1}, "run_changed")
	check(t, e, s, RequiredScope{"p", "t", "r", 2}, "handoff_changed")
	bad := e
	bad.CleanupConfirmed = false
	check(t, bad, s, authorized, "cleanup_unconfirmed")
	bad = e
	bad.ExitCode = nil
	check(t, bad, s, authorized, "exit_unknown")
	n := 1
	bad.ExitCode = &n
	check(t, bad, s, authorized, "process_failed")
	bad = e
	bad.PostInputDigest = Digest("other")
	check(t, bad, s, authorized, "concurrent_change")
	bad = e
	bad.VerdictSource = "suite_passed"
	check(t, bad, s, authorized, "invalid_receipt")
	raw, err := json.Marshal(e)
	if err != nil || strings.Contains(string(raw), "private-secret") || strings.Contains(string(raw), "linux") || strings.Contains(string(raw), "go test") {
		t.Fatal("raw inputs leaked")
	}
	if Digest("ab", "c") == Digest("a", "bc") {
		t.Fatal("ambiguous framing")
	}
}
func TestVerificationPurity(t *testing.T) {
	for _, cmd := range []string{"go vet ./...", "go test -race ./internal/store -run=TestMigration", "npm run check", "node --test --require ./scripts/test-network-guard.cjs scripts/control-wiring.test.cjs"} {
		if Classify(cmd) != "" {
			t.Error(cmd)
		}
	}
	for _, cmd := range []string{"go test ./... | cat", "go test .; true", "go test . && true", "go test . > file", "go test .\ntrue", "go test $(date)", "sudo go vet .", "go test -shuffle=on .", "go test -exec=evil .", "go test ../../escape", "go test ./../escape", "curl example.com", "npm run test", "node --test scripts/foo.test.js", "node --test --require ./scripts/test-network-guard.cjs ../foo.test.js", "psql db", "go test -args -live"} {
		in := inputs()
		in.Command = cmd
		s := Fingerprint(in, Digest("tree"), Digest("deps"))
		e := Finalize(receipt(), s, s)
		if e.Reusable || e.InvalidationReason == "" || e.Outcome != RecheckRequired || !e.Valid() {
			t.Error(cmd, e)
		}
	}
}
func TestVerificationUnsafe(t *testing.T) {
	for _, name := range []string{".env", ".npmrc", "credentials.json", "state.db"} {
		root := tempRoot(t)
		write(t, root, name, "secret")
		if s, err := Sample(t.Context(), root, inputs()); err == nil || s.ScopeDigest != "" {
			t.Error(name)
		}
	}
	root := tempRoot(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Sample(ctx, root, inputs()); err == nil {
		t.Fatal("cancelled snapshot")
	}
	if err := os.Symlink(tempRoot(t), filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	if _, err := Sample(t.Context(), root, inputs()); err == nil {
		t.Fatal("symlink allowed")
	}
}
