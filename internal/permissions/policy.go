package permissions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Policy is an explicit user grant tied to one project AND its workspace root.
// It does not bypass path checks, plugin enablement, write leases or run cancellation.
type Policy struct {
	ProjectID    string   `json:"project_id"`
	Root         string   `json:"root"`
	Capabilities []string `json:"capabilities"`
}

// LoadPolicies attaches the authoritative project SQLite store when supplied.
// The legacy standalone overload remains for callers without an app store.
// SQLite mode never reads the old JSON after the import marker is committed.
func (b *Broker) LoadPolicies(path string, stores ...ProjectPolicyStore) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(stores) > 1 || (len(stores) == 1 && stores[0] == nil) || (b.policyStore != nil && len(stores) == 0) {
		return errors.New("invalid project permission store")
	}
	mode, err := loadDefaultMode(path + ".default")
	if err != nil {
		return err
	}
	if len(stores) == 1 {
		if err = stores[0].ImportProjectPolicies(context.Background(), func() ([]Policy, error) {
			legacy, err := readLegacyPolicies(path)
			if err != nil {
				return nil, err
			}
			rows := make([]Policy, 0, len(legacy))
			for _, p := range legacy {
				rows = append(rows, p)
			}
			return rows, nil
		}); err != nil {
			return err
		}
		b.policyStore, b.policies, b.policyPath = stores[0], nil, ""
	} else {
		policies, err := readLegacyPolicies(path)
		if err != nil {
			return err
		}
		b.policies, b.policyPath = policies, path
	}
	b.defaultMode, b.defaultPath = mode, path+".default"
	return nil
}

func readLegacyPolicies(path string) (map[string]Policy, error) {
	policies := map[string]Policy{}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return policies, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 128*1024+1))
	if err != nil || len(raw) > 128*1024 || json.Unmarshal(raw, &policies) != nil || policies == nil {
		return nil, errors.New("invalid permission policy file")
	}
	for id, p := range policies {
		if id == "" || id != p.ProjectID || !validPolicyRoot(p.Root) || validatePolicy(p.Capabilities) != nil {
			return nil, errors.New("invalid permission policy")
		}
		p.Root = policyRoot(p.Root)
		p.Capabilities = append([]string{}, p.Capabilities...)
		policies[id] = p
	}
	return policies, nil
}
func validatePolicy(caps []string) error {
	if len(caps) > len(capabilities) {
		return errors.New("too many permission capabilities")
	}
	seen := map[string]bool{}
	for _, cap := range caps {
		if !ValidCapability(cap) || seen[cap] {
			return errors.New("invalid or duplicate permission capability")
		}
		seen[cap] = true
	}
	return nil
}
func (b *Broker) Policy(projectID, root string) Policy {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.effectivePolicyLocked(projectID, root)
	p.Capabilities = append([]string{}, p.Capabilities...)
	return p
}
func (b *Broker) grantedLocked(run Run, capability string) bool {
	p := b.effectivePolicyLocked(run.ProjectID, run.Root)
	for _, cap := range p.Capabilities {
		if cap == capability {
			return true
		}
	}
	return false
}
func (b *Broker) savePolicyLocked(p Policy, expected *int64) error {
	if p.ProjectID == "" || !validPolicyRoot(p.Root) {
		return errors.New("project and absolute root required")
	}
	if err := validatePolicy(p.Capabilities); err != nil {
		return err
	}
	p.Root = policyRoot(p.Root)
	p.Capabilities = append([]string{}, p.Capabilities...)
	sort.Strings(p.Capabilities)
	if b.policyStore != nil {
		old, err := b.policyRecordLocked(p.ProjectID)
		if err != nil {
			return err
		}
		if expected == nil && old.BindingRevision != 0 || expected != nil && *expected != old.BindingRevision {
			return ErrPolicyBindingChanged
		}
		return b.policyStore.PutProjectPolicy(context.Background(), ProjectPolicyRecord{Policy: p, Explicit: true, BindingRevision: old.BindingRevision})
	}
	next := make(map[string]Policy, len(b.policies)+1)
	for id, v := range b.policies {
		next[id] = v
	}
	next[p.ProjectID] = p
	return b.persistPoliciesLocked(next)
}
func (b *Broker) persistPoliciesLocked(next map[string]Policy) error {
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if len(raw) > 128*1024 {
		return errors.New("permission policy exceeds 128 KiB")
	}
	if b.policyPath != "" {
		dir := filepath.Dir(b.policyPath)
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, ".permissions-*")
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
			err = os.Rename(f.Name(), b.policyPath)
		}
		if err != nil {
			return err
		}
	}
	b.policies = next
	return nil
}
func (b *Broker) SetPolicy(p Policy) error { return b.SetPolicyAt(p, nil) }

// SetPolicyAt rejects a stale permission update even if the project later
// returns to the same path. A nil binding is only accepted before first rebind.
func (b *Broker) SetPolicyAt(p Policy, expected *int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.savePolicyLocked(p, expected); err != nil {
		return err
	}
	// Applying a grant also releases matching currently pending requests.
	for _, e := range b.requests {
		if e.request.Status != "pending" || e.request.AllowedScopes[0] != "" || !time.Now().Before(e.request.ExpiresAt) {
			continue
		}
		for _, run := range b.runs {
			if run.RunID == e.request.RunID && b.activeLocked(run) && b.grantedLocked(run, e.request.Capability) {
				e.request.Status = "allowed"
				e.decision <- true
				break
			}
		}
	}
	return nil
}

// ResolveScope can persist exactly this capability for the live request's project.
// Only the authenticated workbench exposes this operation, never a runtime tool.
func (b *Broker) ResolveScope(id string, allow bool, scope string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scope != "" && scope != "once" && scope != "project" && scope != "run" {
		return errors.New("invalid approval scope")
	}
	if scope == "project" && !allow {
		return errors.New("persistent denial is not supported")
	}
	e, ok := b.requests[id]
	if !ok {
		return errors.New("approval not found")
	}
	if e.request.Status != "pending" {
		return errors.New("approval already resolved")
	}
	if e.request.AllowedScopes[0] != "" && scope != "" && scope != "once" {
		return errors.New("this operation can only be approved once")
	}
	var live *Run
	for _, run := range b.runs {
		if run.RunID == e.request.RunID && b.activeLocked(run) {
			copy := run
			live = &copy
			break
		}
	}
	if live == nil || live.BindingRevision != e.request.BindingRevision || !time.Now().Before(e.request.ExpiresAt) {
		return ErrInactive
	}
	if scope == "run" {
		cap := e.request.Capability
		if !allow || (cap != "computer_observe" && cap != "computer_control") {
			return errors.New("run consent is only available for desktop observation or control")
		}
		if b.desktopGrants == nil {
			b.desktopGrants = make(map[string]map[string]bool)
		}
		if b.desktopGrants[live.RunID] == nil {
			b.desktopGrants[live.RunID] = make(map[string]bool)
		}
		b.desktopGrants[live.RunID][cap] = true
	}
	if scope == "project" {
		p := b.effectivePolicyLocked(live.ProjectID, live.Root)
		p.Capabilities = append([]string{}, p.Capabilities...)
		if !b.grantedLocked(*live, e.request.Capability) {
			p.Capabilities = append(p.Capabilities, e.request.Capability)
		}
		if err := b.savePolicyLocked(p, &live.BindingRevision); err != nil {
			return err
		}
	}
	if allow {
		e.request.Status = "allowed"
	} else {
		e.request.Status = "denied"
	}
	e.decision <- allow
	return nil
}
