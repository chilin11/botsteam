package permissions

import (
	"context"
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
	p, _ := b.policyStateLocked(projectID, root)
	return p.Policy
}

func (b *Broker) policyStateLocked(projectID, root string) (PolicyState, error) {
	root = policyRoot(root)
	p := Policy{projectID, root, []string{}}
	row, err := b.policyRecordLocked(projectID)
	out := PolicyState{Policy: p, BindingRevision: row.BindingRevision}
	if err != nil {
		return out, err
	} // missing DB is not permission to inherit trusted
	if row.Root != root && (row.Explicit || row.BindingRevision > 0) {
		return out, nil
	}
	if row.Explicit {
		out.Policy = row.Policy
		return out, nil
	}
	out.InheritsDefault = true
	if projectID != "" && validPolicyRoot(root) {
		out.Capabilities = modeCapabilities[b.defaultMode]
	}
	return out, nil
}

type PolicyState struct {
	Policy
	InheritsDefault bool  `json:"inherits_default"`
	BindingRevision int64 `json:"binding_revision"`
}

func (b *Broker) PolicyState(projectID, root string) PolicyState {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, _ := b.policyStateLocked(projectID, root)
	p.Capabilities = append([]string{}, p.Capabilities...)
	return p
}

// ResetPolicy removes an explicit project override only after its removal is durable.
func (b *Broker) ResetPolicy(projectID, root string) error {
	return b.ResetPolicyAt(projectID, root, nil)
}

func (b *Broker) ResetPolicyAt(projectID, root string, expected *int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if projectID == "" || !validPolicyRoot(policyRoot(root)) {
		return errors.New("project and absolute root required")
	}
	if b.policyStore != nil {
		old, err := b.policyRecordLocked(projectID)
		if err != nil {
			return err
		}
		if expected == nil && old.BindingRevision != 0 || expected != nil && *expected != old.BindingRevision {
			return ErrPolicyBindingChanged
		}
		return b.policyStore.PutProjectPolicy(context.Background(), ProjectPolicyRecord{
			Policy: Policy{ProjectID: projectID, Root: policyRoot(root), Capabilities: []string{}}, BindingRevision: old.BindingRevision,
		})
	}
	next := make(map[string]Policy, len(b.policies))
	for id, policy := range b.policies {
		if id != projectID {
			next[id] = policy
		}
	}
	return b.persistPoliciesLocked(next)
}
