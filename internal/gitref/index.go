package gitref

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Git writes index.lock and renames it; never modify a shared inode in place.
func cloneIndex(cache, scratch string, link func(string, string) error) error {
	st, err := os.Lstat(cache)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return os.ErrInvalid
	}
	if link(cache, scratch) == nil {
		return nil
	}
	src, err := os.Open(cache)
	if err != nil {
		return err
	}
	defer src.Close()
	if now, err := src.Stat(); err != nil || !os.SameFile(st, now) {
		return os.ErrInvalid
	}
	dst, err := os.OpenFile(scratch, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err = errors.Join(err, dst.Close()); err != nil {
		return err
	}
	// Keep Git's racy-index timestamp when the filesystem requires a copy.
	return os.Chtimes(scratch, st.ModTime(), st.ModTime())
}

const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

func seedIndex(ctx context.Context, dir, prefix string, env []string, cache, scratch string) error {
	raw, err := runGit(ctx, dir, nil, 256, "rev-parse", "--verify", "-q", "HEAD^{tree}")
	head := strings.TrimSpace(string(raw))
	var exit *exec.ExitError
	if err != nil {
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || ctx.Err() != nil {
			return err
		}
		head = emptyTree
	}
	if !safeCommit.MatchString(head) {
		return ErrBadRef
	}
	if err = cloneIndex(cache, scratch, os.Link); os.IsNotExist(err) {
		if head == emptyTree {
			return nil
		}
		_, err = runGit(ctx, dir, env, 256, "read-tree", head)
		return err
	} else if err != nil {
		return err
	}

	// A previously untracked file may now be ignored, or a tracked but
	// ignored file may have reappeared. Only membership changes can do this.
	if prefix == "" {
		names, err := runGit(ctx, dir, env, maxOutputBytes, "diff-index", "--cached", "--name-only", "-z", "--no-renames", "--diff-filter=AD", head, "--")
		if err != nil && !errors.Is(err, ErrTooLarge) {
			return err
		}
		if err == nil {
			if len(names) == 0 {
				return nil
			}
			_, err = runGitInput(ctx, dir, env, bytes.NewReader(names), maxOutputBytes, "check-ignore", "--no-index", "-z", "--stdin")
			if errors.As(err, &exit) && exit.ExitCode() == 1 && ctx.Err() == nil {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
	// A one-tree merge preserves stat data for unchanged HEAD entries while
	// resetting out-of-scope entries for a subdirectory capture.
	_, err = runGit(ctx, dir, env, 256, "read-tree", "-m", "-i", head)
	return err
}
