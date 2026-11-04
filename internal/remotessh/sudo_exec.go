package remotessh

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"botsteam/internal/process"
)

// RunSudoExec is a small elevated supervisor, NOT a daemon or a second agent.
// It never reads a password. After sudo authenticates, its stdin is a lifetime
// pipe owned by the unprivileged helper. EOF/signals stop its own command group.
// The explicit cleanup marker is required before a sudo job can be confirmed.
func RunSudoExec(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 2 || len(args[0]) != 48 || strings.Trim(args[0], "0123456789abcdef") != "" || len(args[1]) == 0 || len(args[1]) > 65536 || strings.ContainsRune(args[1], 0) {
		return 125
	}
	nonce := args[0]
	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	if _, err := fmt.Fprint(stderr, "__BOTSTEAM_EXEC_"+nonce+"__"); err != nil {
		return 125
	}
	input := bufio.NewReader(stdin)
	started := make(chan bool, 1)
	go func() { line, err := input.ReadString('\n'); started <- err == nil && line == "START\n" }()
	select {
	case ok := <-started:
		if !ok {
			return 125
		}
	case <-signals.Done():
		return 125
	case <-time.After(30 * time.Second):
		return 125
	}
	cmd := exec.Command("/bin/bash", "-c", args[1])
	cmd.Stdout = stdout
	cmd.Stderr = stderr // nil stdin is /dev/null
	sup, err := process.Start(cmd)
	if err != nil {
		_, _ = fmt.Fprint(stderr, "__BOTSTEAM_CLEAN_"+nonce+"__")
		return 125
	}
	eof := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, input); close(eof) }()
	select {
	case <-sup.Done():
	case <-eof:
	case <-signals.Done():
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	err = sup.Stop(ctx)
	cancel()
	if err != nil {
		return 125
	}
	_, _ = fmt.Fprint(stderr, "__BOTSTEAM_CLEAN_"+nonce+"__")
	wait := sup.Wait()
	if wait == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(wait, &exit) && exit.ExitCode() >= 0 {
		return exit.ExitCode()
	}
	return 125
}
