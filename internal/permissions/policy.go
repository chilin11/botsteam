package permissions

import (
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

func (b *Broker) LoadPolicies(path string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	policies := map[string]Policy{}
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		raw, e := io.ReadAll(io.LimitReader(f, 128*1024+1))
		if e != nil || len(raw) > 128*1024 || json.Unmarshal(raw, &policies) != nil {
			return errors.New("invalid permission policy file")
		}
		for id, p := range policies {
			if id != p.ProjectID || !filepath.IsAbs(p.Root) || validatePolicy(p.Capabilities) != nil {
				return errors.New("invalid permission policy")
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	b.policies, b.policyPath = policies, path
	return nil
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
	p := b.policies[projectID]
	if p.Root != filepath.Clean(root) {
		return Policy{projectID, filepath.Clean(root), []string{}}
	}
	p.Capabilities = append([]string{}, p.Capabilities...)
	return p
}
func (b *Broker) grantedLocked(run Run, capability string) bool {
	p := b.policies[run.ProjectID]
	if p.Root != filepath.Clean(run.Root) {
		return false
	}
	for _, cap := range p.Capabilities {
		if cap == capability {
			return true
		}
	}
	return false
}
func (b *Broker) savePolicyLocked(p Policy) error {
	if p.ProjectID == "" || !filepath.IsAbs(p.Root) {
		return errors.New("project and absolute root required")
	}
	if err := validatePolicy(p.Capabilities); err != nil {
		return err
	}
	next := make(map[string]Policy, len(b.policies)+1)
	for id, v := range b.policies {
		next[id] = v
	}
	p.Root = filepath.Clean(p.Root)
	p.Capabilities = append([]string{}, p.Capabilities...)
	sort.Strings(p.Capabilities)
	next[p.ProjectID] = p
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
func (b *Broker) SetPolicy(p Policy) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.savePolicyLocked(p); err != nil {
		return err
	}
	// Applying a grant also releases matching currently pending requests.
	for _, e := range b.requests {
		if e.request.Status != "pending" || !time.Now().Before(e.request.ExpiresAt) {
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
	if scope != "" && scope != "once" && scope != "project" {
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
	var live *Run
	for _, run := range b.runs {
		if run.RunID == e.request.RunID && b.activeLocked(run) {
			copy := run
			live = &copy
			break
		}
	}
	if live == nil || !time.Now().Before(e.request.ExpiresAt) {
		return ErrInactive
	}
	if scope == "project" {
		p := b.policies[live.ProjectID]
		if p.Root != filepath.Clean(live.Root) {
			p = Policy{live.ProjectID, filepath.Clean(live.Root), []string{}}
		}
		if !b.grantedLocked(*live, e.request.Capability) {
			p.Capabilities = append(p.Capabilities, e.request.Capability)
		}
		if err := b.savePolicyLocked(p); err != nil {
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
