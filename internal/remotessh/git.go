package remotessh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// GitBaseline is the Git HEAD blob of one workspace file. Tracked=false means
// no repository/commit or an untracked path; it is never a local Git fallback.
type GitBaseline struct {
	Repository bool   `json:"repository"`
	Tracked    bool   `json:"tracked"`
	TooLarge   bool   `json:"too_large,omitempty"`
	Binary     bool   `json:"binary,omitempty"`
	Content    string `json:"content,omitempty"`
}

// gitHead runs ONLY fixed plumbing commands (rev-parse, cat-file) with system
// and global config ignored, no pager/prompt/optional locks/fsmonitor/hooks.
// cat-file never runs textconv, filters or external diff programs.
func gitHead(ctx context.Context, root, rel, private string) (GitBaseline, error) {
	var out GitBaseline
	if runtime.GOOS == "windows" {
		return out, ErrUnsupported
	}
	binary := ""
	for _, candidate := range []string{"/usr/bin/git", "/usr/local/bin/git", "/opt/homebrew/bin/git"} {
		if st, e := os.Stat(candidate); e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0 {
			binary = candidate
			break
		}
	}
	if binary == "" {
		return out, nil // Git is an explicit project tool; absence means no baseline
	}
	// safe.directory is limited to this chosen root: a shared repository owned by
	// another account still yields a baseline. Only rev-parse/cat-file run here.
	run := func(limit int64, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "safe.directory=" + root, "--no-pager", "-C", root}, args...)...)
		cmd.Env = isolatedEnv(private, map[string]string{"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_TERMINAL_PROMPT": "0", "GIT_OPTIONAL_LOCKS": "0"})
		cmd.Stdin, cmd.Stderr = nil, io.Discard
		cmd.WaitDelay = time.Second
		var buf limitBuffer
		cmd.Stdout = &buf
		if e := cmd.Run(); e != nil {
			return nil, e
		}
		if int64(len(buf.b)) > limit || buf.overflow {
			return nil, errors.New("git output exceeds bound")
		}
		return buf.b, nil
	}
	if _, e := run(256, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); e != nil {
		return out, nil // not a repository, no commit, or Git unavailable
	}
	out.Repository = true
	size, e := run(64, "cat-file", "-s", "HEAD:"+rel)
	if e != nil {
		return out, nil // untracked at HEAD
	}
	out.Tracked = true
	n, e := strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64)
	if e != nil {
		return out, errors.New("invalid git blob size")
	}
	if n > MaxTextBytes {
		out.TooLarge = true
		return out, nil
	}
	blob, e := run(MaxTextBytes, "cat-file", "blob", "HEAD:"+rel)
	if e != nil {
		return out, e
	}
	if !utf8.Valid(blob) || bytes.IndexByte(blob, 0) >= 0 {
		out.Binary = true
		return out, nil
	}
	out.Content = string(blob)
	return out, nil
}

func (w *FileWorkspace) GitHead(ctx context.Context, p, private string) (GitBaseline, error) {
	if e := relative(p, false); e != nil {
		return GitBaseline{}, e
	}
	return gitHead(ctx, w.ref.CanonicalRoot, p, private)
}

func (w *remoteWorkspace) GitHead(ctx context.Context, p string) (GitBaseline, error) {
	var out GitBaseline
	e := w.call(ctx, "git_head", p, "", "", &out)
	return out, e
}

// notFound normalizes missing-file errors so they survive the wire.
func notFound(e error) error {
	if e != nil && (os.IsNotExist(e) || errors.Is(e, os.ErrNotExist)) {
		return ErrNotFound
	}
	return e
}
