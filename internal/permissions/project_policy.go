package permissions

import (
	"context"
	"errors"
)

// ProjectPolicyRecord also exists for non-explicit overrides after a reset so
// that resetting permissions never erases the workspace binding fence.
type ProjectPolicyRecord struct {
	Policy
	BindingRevision int64
	Explicit        bool
}

var ErrPolicyBindingChanged = errors.New("project permission binding changed")

type ProjectPolicyStore interface {
	ImportProjectPolicies(context.Context, func() ([]Policy, error)) error
	ProjectPolicy(context.Context, string) (ProjectPolicyRecord, error)
	PutProjectPolicy(context.Context, ProjectPolicyRecord) error
}

func (b *Broker) policyRecordLocked(projectID string) (ProjectPolicyRecord, error) {
	if b.policyStore != nil && projectID != "" {
		return b.policyStore.ProjectPolicy(context.Background(), projectID)
	}
	p, exists := b.policies[projectID]
	return ProjectPolicyRecord{Policy: p, Explicit: exists}, nil
}

func (b *Broker) bindingCurrentLocked(run Run) bool {
	if b.policyStore == nil || run.ProjectID == "" {
		return true
	}
	p, err := b.policyRecordLocked(run.ProjectID)
	root := run.Root
	if run.WorkspaceMissing != "" {
		// The empty temporary CWD is not the project's binding. Runtime
		// workspace tools remain disabled; this only authenticates the Run.
		root = run.WorkspaceMissing
	}
	return err == nil && p.BindingRevision == run.BindingRevision && (p.BindingRevision == 0 || p.Root == policyRoot(root))
}

// BindingRevision is the epoch observed at Run registration, not a permission
// revision. Legacy workflows without a workspace binding use zero.
func (b *Broker) liveBindingLocked(runID string) int64 {
	for _, run := range b.runs {
		if run.RunID == runID {
			return run.BindingRevision
		}
	}
	return -1
}
