package acp

import (
	"fmt"
	"io"

	"botsteam/internal/sshmcp"
)

// Helper subcommands the backend binary serves to agy (os.Executable is the
// command in hooks and MCP entries).
const (
	runGuardCommand         = "ssh-run-mcp-guard"
	sshRelayCommand         = "ssh-mcp-stdio"
	coordinatorRelayCommand = "coordinator-mcp-stdio"
)

// HelperMain runs one agy-facing helper subcommand and reports whether args
// named one. Hook names from earlier releases still route to the Run-bound
// guard, which denies everything without this process's binding, so a stale
// hook can never fall through to starting a server.
func HelperMain(args []string, in io.Reader, out io.Writer) (bool, error) {
	if len(args) < 2 {
		return false, nil
	}
	switch args[1] {
	case runGuardCommand, "ssh-mcp-guard", "ssh-coordinator-mcp-guard":
		return true, SSHRunGuard(in, out)
	case mcpLazyCommand:
		return true, mcpLazyMain(args[2:], in, out)
	case mcpExecCommand:
		return true, mcpExec(args[2:])
	case mcpHTTPCommand:
		return true, mcpHTTPRelay(in, out)
	case sshRelayCommand, coordinatorRelayCommand:
		if len(args) == 4 {
			return true, sshmcp.RelayEndpoint(args[2], args[3], in, out)
		}
		if len(args) != 3 || args[2] == "" {
			return true, fmt.Errorf("usage: %s <socket>", args[1])
		}
		return true, sshmcp.Relay(args[2], in, out)
	}
	return false, nil
}
