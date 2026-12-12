package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"botsteam/internal/safefile"
)

const sshBindingEnv = "BOTSTEAM_ACP_SSH_BINDING"
const sshBindingFile = "ssh-session.json"

// SSH and quota checks need no native developer tools. Do not pass through the host's agent
// sockets, cloud credentials, shell startup scripts, or arbitrary search paths.
// System paths and account-specific values are added by the Windows launcher.
func windowsServiceBase(env []string, shared bool) []string {
	out := make([]string, 0, 20)
	for _, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "TMP", "TEMP", "TMPDIR", "NO_COLOR", "AGY_CLI_DISABLE_AUTO_UPDATE", "LANG", "LC_ALL", "TZ", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR":
			out = append(out, kv)
		case "USERPROFILE", "HOME", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA":
			if shared {
				out = append(out, kv)
			}
		}
	}
	return out
}

type sshRunBinding struct {
	SessionID   string `json:"session_id"`
	Coordinator bool   `json:"coordinator,omitempty"`
	Delivery    bool   `json:"delivery,omitempty"`
}

// The hook trust comes from the launched process's private binding, never from
// model arguments, project content or a previous Run's MCP/session metadata.
func SSHRunGuard(input io.Reader, output io.Writer) error {
	binding := readSSHRunBinding(os.Getenv(sshBindingEnv))
	return runSSHGuard(input, output, func(payload []byte, name string) bool {
		var conversation string
		return binding.SessionID != "" && json.Unmarshal(hookField(payload, "conversationId"), &conversation) == nil &&
			conversation == binding.SessionID && sshAllowedTool(name, binding.Coordinator, binding.Delivery)
	})
}

func readSSHRunBinding(path string) sshRunBinding {
	if !filepath.IsAbs(path) || filepath.Base(path) != sshBindingFile {
		return sshRunBinding{}
	}
	if !privateDir(filepath.Dir(path)) {
		return sshRunBinding{}
	}
	st, err := os.Lstat(path)
	if err != nil || !safefile.PrivateRegular(path, st) || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) || st.Size() > 512 {
		return sshRunBinding{}
	}
	f, err := os.Open(path)
	if err != nil {
		return sshRunBinding{}
	}
	defer f.Close()
	if current, err := f.Stat(); err != nil || !os.SameFile(st, current) {
		return sshRunBinding{}
	}
	raw, err := io.ReadAll(io.LimitReader(f, 513))
	if len(raw) > 512 {
		return sshRunBinding{}
	}
	var binding sshRunBinding
	if err != nil || json.Unmarshal(raw, &binding) != nil || !safeSessionID.MatchString(binding.SessionID) {
		return sshRunBinding{}
	}
	return binding
}

func (p *agentProc) bindSSHSession(id string, coordinator bool, delivery ...bool) error {
	if p.sshBinding == "" {
		return nil
	}
	if !safeSessionID.MatchString(id) {
		return errors.New("invalid native SSH session identity")
	}
	raw, _ := json.Marshal(sshRunBinding{SessionID: id, Coordinator: coordinator, Delivery: slices.Contains(delivery, true)})
	return writeFileAtomic(p.sshBinding, raw)
}

func (p *agentProc) revokeSSHSession() {
	if p.sshBinding != "" {
		_ = os.Remove(p.sshBinding)
	}
}

func ensureSSHWorkspaceHook(path string, hook []byte) error {
	if raw, err := os.ReadFile(path); err == nil {
		if bytes.Equal(raw, hook) {
			return nil // concurrent Runs use identical bytes, with no rewrite
		}
		if !onlySSHGate(raw) {
			return errors.New("private SSH workspace has other Antigravity hooks")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeFileAtomic(path, hook); err != nil {
		return err
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, hook) {
		return errors.New("SSH ACP policy verification failed")
	}
	return nil
}
