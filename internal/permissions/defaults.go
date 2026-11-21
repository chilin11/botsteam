package permissions

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Defaults are explicit user-selected fallback grants, not a sandbox or tool enablement.
// Sudo and desktop access remain outside all presets.
var modeCapabilities = map[string][]string{
	"ask":     {},
	"files":   {"file_write"},
	"trusted": {"file_write", "shell", "plugin_execute", "mcp_execute", "network", "browser_read", "browser_observe", "browser_control"},
}

type DefaultPolicy struct {
	Mode         string   `json:"mode"`
	Capabilities []string `json:"capabilities"`
}

func loadDefaultMode(path string) (string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "ask", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1025))
	var value struct {
		Mode string `json:"mode"`
	}
	if err != nil || len(raw) > 1024 || json.Unmarshal(raw, &value) != nil {
		return "", errors.New("invalid default permission policy")
	}
	if _, ok := modeCapabilities[value.Mode]; !ok {
		return "", errors.New("invalid default permission mode")
	}
	return value.Mode, nil
}

func (b *Broker) DefaultPolicy() DefaultPolicy {
	b.mu.Lock()
	defer b.mu.Unlock()
	mode := b.defaultMode
	if mode == "" {
		mode = "ask"
	}
	return DefaultPolicy{Mode: mode, Capabilities: append([]string{}, modeCapabilities[mode]...)}
}

func (b *Broker) SetDefaultMode(mode string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := modeCapabilities[mode]; !ok {
		return errors.New("invalid default permission mode")
	}
	if b.defaultPath != "" {
		raw, _ := json.Marshal(struct {
			Mode string `json:"mode"`
		}{mode})
		dir := filepath.Dir(b.defaultPath)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, ".permission-default-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if _, err = f.Write(raw); err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(f.Name(), b.defaultPath)
		}
		if err != nil {
			return err
		}
	}
	// Do not automatically answer pending approvals. Only subsequent checks inherit it.
	b.defaultMode = mode
	return nil
}

func (b *Broker) effectivePolicyLocked(projectID, root string) Policy {
	root = policyRoot(root)
	if p, exists := b.policies[projectID]; exists {
		if p.Root == root {
			return p
		}
		// A moved/rebound workspace never inherits an old grant or a broader default.
		return Policy{projectID, root, []string{}}
	}
	p := Policy{projectID, root, []string{}}
	if projectID != "" && validPolicyRoot(root) {
		p.Capabilities = modeCapabilities[b.defaultMode]
	}
	return p
}

type PolicyState struct {
	Policy
	InheritsDefault bool `json:"inherits_default"`
}

func (b *Broker) PolicyState(projectID, root string) PolicyState {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.effectivePolicyLocked(projectID, root)
	p.Capabilities = append([]string{}, p.Capabilities...)
	_, exists := b.policies[projectID]
	return PolicyState{Policy: p, InheritsDefault: !exists}
}

// ResetPolicy removes an explicit project override only after its removal is durable.
func (b *Broker) ResetPolicy(projectID, root string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if projectID == "" || !validPolicyRoot(policyRoot(root)) {
		return errors.New("project and absolute root required")
	}
	next := make(map[string]Policy, len(b.policies))
	for id, policy := range b.policies {
		if id != projectID {
			next[id] = policy
		}
	}
	return b.persistPoliciesLocked(next)
}
