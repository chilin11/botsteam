package verification

import (
	"regexp"
	"time"
)

const (
	RecheckRequired   = "recheck_required"
	ProcessExited     = "process_exited"
	ProcessStatusOnly = "process_status_only_not_test_verdict"
)

type Evidence struct {
	ID                 string    `json:"id"`
	ProjectID          string    `json:"project_id"`
	TaskID             string    `json:"task_id"`
	RunID              string    `json:"run_id"`
	CommandJobID       string    `json:"command_job_id,omitempty"`
	CallID             string    `json:"call_id,omitempty"`
	HandoffRevision    int       `json:"handoff_revision"`
	WorkspaceIdentity  string    `json:"workspace_identity"`
	ScopeDigest        string    `json:"scope_digest"`
	DependencyDigest   string    `json:"dependency_digest"`
	EnvironmentDigest  string    `json:"environment_digest"`
	CommandDigest      string    `json:"command_digest"`
	InputDigest        string    `json:"input_digest"`
	PostInputDigest    string    `json:"post_input_digest"`
	StartedAt          time.Time `json:"started_at"`
	FinishedAt         time.Time `json:"finished_at"`
	ExitCode           *int      `json:"exit_code"`
	CleanupConfirmed   bool      `json:"cleanup_confirmed"`
	Outcome            string    `json:"outcome"`
	VerdictSource      string    `json:"verdict_source"`
	Reusable           bool      `json:"reusable"`
	InvalidationReason string    `json:"invalidation_reason,omitempty"`
}

// RequiredScope identifies one explicitly authorized delivery, not the consumer.
type RequiredScope struct {
	ProjectID, TaskID, RunID string
	HandoffRevision          int
}

func reason(code string) string {
	switch code {
	case "shell_syntax", "command_not_allowed", "external_state", "incomplete_inputs", "unsafe_path", "writes_untracked", "snapshot_incomplete", "concurrent_change", "cleanup_unconfirmed", "exit_unknown", "process_failed", "invalid_receipt", "invalidated":
		return code
	default:
		return "invalid_receipt"
	}
}

func complete(s Snapshot) bool {
	return validDigest(s.WorkspaceIdentity) && validDigest(s.ScopeDigest) && validDigest(s.DependencyDigest) && validDigest(s.EnvironmentDigest) && validDigest(s.CommandDigest) && validDigest(s.InputDigest)
}

func mismatch(e Evidence, s Snapshot) string {
	switch {
	case s.InvalidationReason != "":
		return reason(s.InvalidationReason)
	case !complete(s):
		return "snapshot_incomplete"
	case s.WriteEpoch == "":
		return "writes_untracked"
	case e.WorkspaceIdentity != s.WorkspaceIdentity:
		return "workspace_changed"
	case e.DependencyDigest != s.DependencyDigest:
		return "dependencies_changed"
	case e.ScopeDigest != s.ScopeDigest:
		return "scope_changed"
	case e.EnvironmentDigest != s.EnvironmentDigest:
		return "environment_changed"
	case e.CommandDigest != s.CommandDigest:
		return "command_changed"
	case e.InputDigest != s.InputDigest:
		return "input_changed"
	}
	return ""
}

func processReason(e Evidence) string {
	switch {
	case !e.CleanupConfirmed:
		return "cleanup_unconfirmed"
	case e.ExitCode == nil:
		return "exit_unknown"
	case *e.ExitCode != 0:
		return "process_failed"
	case e.StartedAt.IsZero() || e.FinishedAt.Before(e.StartedAt):
		return "invalid_receipt"
	}
	return ""
}

// Finalize overwrites all derived fields. Revision zero is private staging only.
func Finalize(e Evidence, before, after Snapshot) Evidence {
	e.WorkspaceIdentity, e.ScopeDigest, e.DependencyDigest = before.WorkspaceIdentity, before.ScopeDigest, before.DependencyDigest
	e.EnvironmentDigest, e.CommandDigest, e.InputDigest = before.EnvironmentDigest, before.CommandDigest, before.InputDigest
	e.PostInputDigest = after.InputDigest
	e.VerdictSource = ProcessStatusOnly
	e.InvalidationReason = processReason(e)
	if e.InvalidationReason == "" {
		switch {
		case before.InvalidationReason != "":
			e.InvalidationReason = reason(before.InvalidationReason)
		case after.InvalidationReason != "":
			e.InvalidationReason = reason(after.InvalidationReason)
		case !complete(before) || !complete(after):
			e.InvalidationReason = "snapshot_incomplete"
		case before.WriteEpoch == "" || after.WriteEpoch == "":
			e.InvalidationReason = "writes_untracked"
		case before.WriteEpoch != after.WriteEpoch || mismatch(e, after) != "":
			e.InvalidationReason = "concurrent_change"
		}
	}
	e.Reusable = e.InvalidationReason == ""
	e.Outcome = RecheckRequired
	if e.Reusable {
		e.Outcome = ProcessExited
	}
	return e
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,256}$`)

// Valid enforces the private persistence boundary, including closed enums. Only
// executor-generated IDs may be supplied, never command text or log handles.
func (e Evidence) Valid() bool {
	if e.HandoffRevision < 0 || e.StartedAt.IsZero() || e.FinishedAt.Before(e.StartedAt) || e.VerdictSource != ProcessStatusOnly || e.CommandJobID == "" && e.CallID == "" {
		return false
	}
	for _, id := range []string{e.ID, e.ProjectID, e.TaskID, e.RunID} {
		if !identifier.MatchString(id) {
			return false
		}
	}
	for _, id := range []string{e.CommandJobID, e.CallID} {
		if id != "" && !identifier.MatchString(id) {
			return false
		}
	}
	for _, d := range []string{e.WorkspaceIdentity, e.ScopeDigest, e.DependencyDigest, e.EnvironmentDigest, e.CommandDigest, e.InputDigest, e.PostInputDigest} {
		if !(d == "" && !e.Reusable) && !validDigest(d) {
			return false
		}
	}
	if !e.Reusable {
		return e.Outcome == RecheckRequired && reason(e.InvalidationReason) == e.InvalidationReason
	}
	return e.Outcome == ProcessExited && e.InvalidationReason == "" && processReason(e) == "" && e.InputDigest == e.PostInputDigest
}

// Match returns an empty reason only for a current process receipt. It does
// not imply a suite verdict or authorize access to any other delivery.
func Match(e Evidence, current Snapshot, required RequiredScope) (bool, string) {
	switch {
	case e.ProjectID != required.ProjectID || e.TaskID != required.TaskID:
		return false, "task_not_authorized"
	case e.RunID != required.RunID:
		return false, "run_changed"
	case required.HandoffRevision <= 0 || e.HandoffRevision != required.HandoffRevision:
		return false, "handoff_changed"
	case !e.Reusable:
		return false, reason(e.InvalidationReason)
	case processReason(e) != "":
		return false, processReason(e)
	case e.InputDigest != e.PostInputDigest:
		return false, "concurrent_change"
	case !e.Valid():
		return false, "invalid_receipt"
	}
	why := mismatch(e, current)
	return why == "", why
}
