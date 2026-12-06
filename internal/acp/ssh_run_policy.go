package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
)

const sshBindingEnv = "BOTSTEAM_ACP_SSH_BINDING"
const sshBindingFile = "ssh-session.json"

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
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 512 {
		return sshRunBinding{}
	}
	raw, err := os.ReadFile(path)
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
