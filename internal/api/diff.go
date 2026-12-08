package api

import (
	"botsteam/internal/gitref"
	"botsteam/internal/safefile"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Diff limits keep one request bounded in time and memory.
const (
	maxDiffLines   = 20000
	maxDiffEdits   = 2000
	diffContext    = 3
	gitDiffTimeout = 4 * time.Second
)

type fileDiff struct {
	Path      string `json:"path"`
	Status    string `json:"status"`   // added, modified, deleted, unchanged
	Baseline  string `json:"baseline"` // git_head or none
	Diff      string `json:"diff"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

var (
	errNoSuchFile = errors.New("file not found in the working tree or Git HEAD")
	errTooLarge   = errors.New("file exceeds the 512 KiB diff limit")
)

// readWorkingFile opens through os.Root (no escape via symlink races) and
// never blocks on FIFOs or devices: only regular files up to maxFileBytes.
func readWorkingFile(rootPath, name string) ([]byte, bool, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, errors.New("regular file required")
	}
	if st.Size() > maxFileBytes {
		return nil, true, errTooLarge
	}
	f, err := safefile.OpenRegular(root, name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil, false, errors.New("regular file required")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err == nil && len(raw) > maxFileBytes {
		return nil, true, errTooLarge
	}
	return raw, true, err
}

// git runs plumbing without optional locks, pagers, prompts or fsmonitor
// hooks. Only attribute and config lookups consult user/system config; none
// of these commands run filters, diff drivers, or textconv.
func git(ctx context.Context, dir string, limit int64, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gitDiffTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "--no-pager"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"}
	if args[0] == "check-attr" || args[0] == "config" {
		// Git for Windows can set core.autocrlf in the installation config.
		for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "USERPROFILE", "PROGRAMDATA"} {
			if value, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
		}
	} else {
		cmd.Env = append(cmd.Env, "HOME="+os.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	}
	cmd.Env = gitref.HostGitEnvironment(cmd.Env)
	cmd.WaitDelay = 500 * time.Millisecond
	var out bytes.Buffer
	lw := &limitedWriter{w: &out, n: limit}
	cmd.Stdout = lw
	err := cmd.Run()
	if lw.over {
		return nil, errTooLarge
	}
	return out.Bytes(), err
}

type limitedWriter struct {
	w    io.Writer
	n    int64
	over bool
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.n {
		l.over = true
		return 0, errTooLarge
	}
	l.n -= int64(len(p))
	return l.w.Write(p)
}

// headBlob returns the file at Git HEAD; tracked=false if the project is not
// in a repository, has no commits, or the path is absent from HEAD.
func headBlob(ctx context.Context, rootPath, name string) ([]byte, bool, error) {
	if _, err := git(ctx, rootPath, 4096, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err != nil {
		return nil, false, nil
	}
	// "HEAD:./x" is an object name relative to cwd, not a pathspec: no globbing.
	object := "HEAD:./" + strings.ReplaceAll(name, string(os.PathSeparator), "/")
	kind, err := git(ctx, rootPath, 64, "cat-file", "-t", object)
	if err != nil {
		return nil, false, nil
	}
	if strings.TrimSpace(string(kind)) != "blob" {
		return nil, false, errors.New("Git HEAD entry is not a regular file")
	}
	sizeOut, err := git(ctx, rootPath, 64, "cat-file", "-s", object)
	if err != nil {
		return nil, false, err
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
	if err != nil {
		return nil, false, err
	}
	if size > maxFileBytes {
		return nil, true, errTooLarge
	}
	data, err := git(ctx, rootPath, maxFileBytes+1, "cat-file", "blob", object)
	return data, err == nil, err
}

func isText(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

func computeFileDiff(ctx context.Context, rootPath, name string) (*fileDiff, error) {
	current, exists, curErr := readWorkingFile(rootPath, name)
	if curErr != nil && !errors.Is(curErr, errTooLarge) {
		return nil, curErr
	}
	base, tracked, baseErr := headBlob(ctx, rootPath, name)
	if baseErr != nil && !errors.Is(baseErr, errTooLarge) {
		return nil, baseErr
	}
	if exists && tracked && curErr == nil && baseErr == nil {
		current = lfFromCheckout(ctx, rootPath, name, current, base)
	}
	return buildFileDiff(name, current, exists, errors.Is(curErr, errTooLarge), base, tracked, errors.Is(baseErr, errTooLarge))
}

// lfFromCheckout only normalizes text relative to an LF blob if Git enables
// EOL conversion for this path. On lookup failure or a blob containing CR,
// keep the original bytes so we don't hide edits.
func lfFromCheckout(ctx context.Context, rootPath, name string, current, base []byte) []byte {
	if bytes.IndexByte(base, '\r') >= 0 || !bytes.Contains(current, []byte("\r\n")) || !isText(current) || !isText(base) {
		return current
	}
	path := strings.ReplaceAll(name, string(os.PathSeparator), "/")
	out, err := git(ctx, rootPath, int64(3*len(path)+1024), "check-attr", "-z", "text", "crlf", "eol", "--", path)
	fields := bytes.Split(out, []byte{0}) // NUL-terminated path, attribute, value triples
	if err != nil || len(fields) != 10 {
		return current
	}
	text, legacy, eol := string(fields[2]), string(fields[5]), string(fields[8])
	if text != "set" && text != "unset" && text != "auto" {
		// Git consults the legacy crlf attribute only when text is unspecified.
		text = legacy
	}
	if text == "unset" { // -text (including the binary macro), or legacy -crlf
		return current
	}
	normalized := bytes.ReplaceAll(current, []byte("\r\n"), []byte("\n"))
	if text == "set" || text == "input" || (text != "auto" && (eol == "lf" || eol == "crlf")) {
		return normalized
	}
	if text != "auto" {
		config, err := git(ctx, rootPath, 64, "config", "--type=bool-or-str", "--get", "core.autocrlf")
		if value := strings.ToLower(strings.TrimSpace(string(config))); err != nil || (value != "true" && value != "input") {
			return current
		}
	}
	// Like Git's text=auto, do not convert data with lone CRs or a high
	// proportion of control bytes. NUL and non-UTF-8 are excluded above.
	var printable, controls int
	for _, b := range normalized {
		switch {
		case b == '\r':
			return current
		case b == '\n':
		case b == '\b' || b == '\t' || b == '\f' || b == 0x1b:
			printable++
		case b < 0x20 || b == 0x7f:
			controls++
		default:
			printable++
		}
	}
	if printable/128 < controls {
		return current
	}
	return normalized
}

// buildFileDiff is shared by local and remote targets; inputs are already read.
func buildFileDiff(name string, current []byte, exists, currentTooLarge bool, base []byte, tracked, baseTooLarge bool) (*fileDiff, error) {
	if !exists && !tracked {
		return nil, errNoSuchFile
	}
	out := &fileDiff{Path: name, Baseline: "none"}
	if tracked {
		out.Baseline = "git_head"
	}
	switch {
	case !tracked:
		out.Status = "added"
	case !exists:
		out.Status = "deleted"
	default:
		out.Status = "modified"
	}
	if currentTooLarge || baseTooLarge {
		out.Truncated = true
		return out, nil
	}
	if exists && tracked && bytes.Equal(current, base) {
		out.Status = "unchanged"
		return out, nil
	}
	if (exists && !isText(current)) || (tracked && !isText(base)) {
		out.Binary = true
		return out, nil
	}
	text, adds, dels, ok := unifiedDiff(splitLines(string(base)), splitLines(string(current)))
	if !ok {
		out.Truncated = true
		return out, nil
	}
	out.Diff, out.Additions, out.Deletions = text, adds, dels
	return out, nil
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

type editOp struct {
	kind byte // ' ', '-', '+'
	a, b int  // line indexes in old/new
}

// myers returns the shortest edit script, or ok=false beyond the bounds.
// Common prefix/suffix are trimmed first; the trace is O(D^2), not O(N*M).
func myers(a, b []string) ([]editOp, bool) {
	if len(a) > maxDiffLines || len(b) > maxDiffLines {
		return nil, false
	}
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(ma), len(mb)
	limit := n + m
	if limit > maxDiffEdits {
		limit = maxDiffEdits
	}
	offset := limit + 1
	v := make([]int, 2*limit+3)
	trace := [][]int{}
	found := n == 0 && m == 0
	for d := 0; d <= limit && !found; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && ma[x] == mb[y] {
				x, y = x+1, y+1
			}
			v[offset+k] = x
			if x >= n && y >= m {
				found = true
			}
		}
		snapshot := make([]int, 2*d+1)
		copy(snapshot, v[offset-d:offset+d+1])
		trace = append(trace, snapshot)
	}
	if !found {
		return nil, false
	}
	at := func(d, k int) int { return trace[d][k+d] }
	middle := []editOp{}
	x, y := n, m
	for d := len(trace) - 1; d > 0; d-- {
		k := x - y
		prevK := k - 1
		if k == -d || (k != d && at(d-1, k-1) < at(d-1, k+1)) {
			prevK = k + 1
		}
		prevX := at(d-1, prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x, y = x-1, y-1
			middle = append(middle, editOp{' ', x, y})
		}
		if x == prevX {
			y--
			middle = append(middle, editOp{'+', x, y})
		} else {
			x--
			middle = append(middle, editOp{'-', x, y})
		}
	}
	for x > 0 && y > 0 {
		x, y = x-1, y-1
		middle = append(middle, editOp{' ', x, y})
	}
	ops := make([]editOp, 0, pre+len(middle)+suf)
	for i := 0; i < pre; i++ {
		ops = append(ops, editOp{' ', i, i})
	}
	for i := len(middle) - 1; i >= 0; i-- {
		op := middle[i]
		ops = append(ops, editOp{op.kind, op.a + pre, op.b + pre})
	}
	for i := 0; i < suf; i++ {
		ops = append(ops, editOp{' ', len(a) - suf + i, len(b) - suf + i})
	}
	return ops, true
}

func unifiedDiff(a, b []string) (string, int, int, bool) {
	ops, ok := myers(a, b)
	if !ok {
		return "", 0, 0, false
	}
	var sb strings.Builder
	adds, dels := 0, 0
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(i-diffContext, 0)
		end := i // grow the hunk while gaps between changes are <= 2*context
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run == len(ops) || run-end > 2*diffContext {
				break
			}
			end = run
		}
		stop := min(end+diffContext, len(ops))
		oldStart, newStart, oldCount, newCount := ops[start].a, ops[start].b, 0, 0
		var body strings.Builder
		for _, op := range ops[start:stop] {
			switch op.kind {
			case ' ':
				oldCount, newCount = oldCount+1, newCount+1
				body.WriteString(" " + a[op.a] + "\n")
			case '-':
				oldCount, dels = oldCount+1, dels+1
				body.WriteString("-" + a[op.a] + "\n")
			case '+':
				newCount, adds = newCount+1, adds+1
				body.WriteString("+" + b[op.b] + "\n")
			}
		}
		fmt.Fprintf(&sb, "@@ -%s +%s @@\n", hunkRange(oldStart, oldCount), hunkRange(newStart, newCount))
		sb.WriteString(body.String())
		i = stop
	}
	return sb.String(), adds, dels, true
}

func hunkRange(start, count int) string {
	if count == 0 {
		return fmt.Sprintf("%d,0", start)
	}
	return fmt.Sprintf("%d,%d", start+1, count)
}
