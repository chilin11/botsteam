package gitref

import (
	"botsteam/internal/process"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
)

// ManagedGit is scoped to worktree lifecycle operations. Never inherit caller
// Git overrides, transport credentials, hooks or optional index refreshes.
func ManagedGit(ctx context.Context, root string, stdin io.Reader, limit int64, args ...string) ([]byte, error) {
	return ManagedPlumbing(ctx, root, stdin, limit, "", 0, args...)
}

// A private index isolates candidate construction. A frozen timestamp makes
// the exact commit reproducible during the second confirmation pass.
func ManagedPlumbing(ctx context.Context, root string, stdin io.Reader, limit int64, index string, stamp int64, args ...string) ([]byte, error) {
	return managedPlumbing(ctx, root, stdin, limit, index, stamp, "", args...)
}

func managedPlumbing(ctx context.Context, root string, stdin io.Reader, limit int64, index string, stamp int64, objects string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	flags := []string{"--no-replace-objects", "--no-pager", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-c", "credential.helper=", "-c", "protocol.allow=never", "-c", "core.attributesFile=" + os.DevNull, "-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "submodule.recurse=false"}
	cmd := exec.Command("git", append(flags, args...)...)
	cmd.Dir = root
	cmd.Stdin = stdin
	cmd.Env = HostGitEnvironment([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_ATTR_NOSYSTEM=1", "LC_ALL=C"})
	if objects != "" {
		cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+objects, "GIT_ALLOW_PROTOCOL=")
	}
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	if stamp > 0 {
		date := "@" + strconv.FormatInt(stamp, 10) + " +0000"
		cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=BotsTeam", "GIT_AUTHOR_EMAIL=workspace@botsteam.invalid", "GIT_COMMITTER_NAME=BotsTeam", "GIT_COMMITTER_EMAIL=workspace@botsteam.invalid", "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	}
	out := &boundedBuf{left: limit}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	proc, err := process.Start(cmd)
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		proc.RequestStop()
	case <-proc.Done():
	}
	err = errors.Join(proc.Wait(), proc.CleanupError(), ctx.Err())
	if out.over {
		err = errors.Join(err, ErrTooLarge)
	}
	if err != nil {
		return out.buf.Bytes(), err
	}
	return out.buf.Bytes(), nil
}
