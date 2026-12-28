package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"botsteam/internal/process"
)

// MCPSignIn runs native `pi mcp login <name>` for one saved HTTP server, with
// PI_CODING_AGENT_DIR set to BotsTeam's private OAuth directory. Pi performs
// discovery, client registration (DCR/CIMD), PKCE, opens the system browser,
// waits on its loopback callback and stores tokens in agentDir/mcp-auth.json
// (0600). The temporary mcp.json holding the entry is removed afterwards.
// Only a Settings action calls this; Runs never sign in or open a browser.
func MCPSignIn(ctx context.Context, piPath, agentDir, name string, entry map[string]any, timeout time.Duration, extraEnv map[string]string) error {
	if timeout <= 0 || timeout > 10*time.Minute {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+15*time.Second)
	defer cancel()
	config := filepath.Join(agentDir, "mcp.json")
	raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{name: entry}})
	if err != nil || os.WriteFile(config, raw, 0600) != nil {
		return errors.New("prepare private MCP sign-in failed")
	}
	defer os.Remove(config)
	cmd := exec.Command(piPath, "mcp", "login", name, "--timeout", strconv.Itoa(int(timeout/time.Second)))
	cmd.Dir = agentDir
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && !strings.HasPrefix(k, "BOTSTEAM_") && !strings.HasPrefix(k, "PI_") {
			env[k] = v
		}
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	env["PI_CODING_AGENT_DIR"], env["NO_COLOR"] = agentDir, "1"
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	output := newSafeBuffer(64 * 1024)
	cmd.Stdout, cmd.Stderr = output, output
	supervisor, err := process.Start(cmd)
	if err != nil {
		return errors.New("start native MCP sign-in failed")
	}
	select {
	case <-supervisor.Done():
	case <-ctx.Done():
		stop, done := context.WithTimeout(context.Background(), 3*time.Second)
		_ = supervisor.Stop(stop)
		done()
		return errors.New("MCP sign-in cancelled or timed out")
	}
	if supervisor.Wait() == nil {
		return nil
	}
	return errors.New(signInFailure(output.String(), entry))
}

// signInFailure keeps Pi's last error line, bounded and without configured
// header values, URL query values or the authorization URL (it carries state).
func signInFailure(text string, entry map[string]any) string {
	secrets := []string{}
	if headers, ok := entry["headers"].(map[string]string); ok {
		for _, v := range headers {
			secrets = append(secrets, v)
		}
	}
	if raw, ok := entry["url"].(string); ok {
		if u, err := url.Parse(raw); err == nil {
			for _, values := range u.Query() {
				secrets = append(secrets, values...)
			}
		}
	}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	last := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "http://") && !strings.HasPrefix(line, "https://") {
			last = line
		}
	}
	for _, s := range secrets {
		if len(s) >= 4 {
			last = strings.ReplaceAll(last, s, "[redacted]")
		}
	}
	last = RedactDiagnostic(last)
	if r := []rune(last); len(r) > 400 {
		last = string(r[:400]) + "…"
	}
	if last == "" {
		return "MCP sign-in failed"
	}
	return "MCP sign-in failed: " + last
}
