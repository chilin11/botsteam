package core

import "time"

type ExecutionBindingKind string
type ExecutionBindingState string

const (
	BindingShared      ExecutionBindingKind  = "shared"
	BindingManaged     ExecutionBindingKind  = "managed_worktree"
	BindingPreparing   ExecutionBindingState = "preparing"
	BindingReady       ExecutionBindingState = "ready"
	BindingLeased      ExecutionBindingState = "leased"
	BindingRetained    ExecutionBindingState = "retained"
	BindingRemoving    ExecutionBindingState = "removing"
	BindingRemoved     ExecutionBindingState = "removed"
	BindingQuarantined ExecutionBindingState = "quarantined"
)

// Internal identities are not HTTP DTOs. LeaseEpoch fences old writers; a
// heartbeat only changes Revision, never WorkspaceRev or the selection version.
type ExecutionBinding struct {
	ID, ProjectID, ConversationID, Scope                                           string
	Kind                                                                           ExecutionBindingKind
	Generation, ProjectBindingRevision                                             int64
	RepositoryIdentity, RepositoryRoot, CommonDir, CanonicalRoot, WorktreeIdentity string `json:"-"`
	BaseCommit, BaseTree, BaseBranch, ObservedHead                                 string
	WorkspaceRev                                                                   int64
	State                                                                          ExecutionBindingState
	LeaseOwner, LeasePurpose                                                       string     `json:"-"`
	LeaseEpoch                                                                     int64      `json:"-"`
	LeaseExpiresAt                                                                 *time.Time `json:"-"`
	Revision                                                                       int64
	LastErrorCode                                                                  string
	CreatedAt, UpdatedAt                                                           time.Time
	RemovedAt                                                                      *time.Time
}
type ExecutionRef struct {
	BindingID                                             string
	Generation, SelectionRevision, ProjectBindingRevision int64
}
type ExecutionTarget struct {
	Ref                                ExecutionRef
	ProjectID, ConversationID          string
	Root, PolicyRoot, WorktreeIdentity string `json:"-"`
	LeaseEpoch                         int64  `json:"-"`
}
