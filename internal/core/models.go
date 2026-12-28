package core

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

// ExecutionMode defines whether a project runs directly with a dedicated bot or delegates via a leader.
type ExecutionMode string

const (
	ModeDirect ExecutionMode = "direct"
	ModeLeader ExecutionMode = "leader"
)

// TaskStatus represents the lifecycle state of a durable task.
type TaskStatus string

const (
	TaskPending     TaskStatus = "pending"
	TaskRunning     TaskStatus = "running"
	TaskCompleted   TaskStatus = "completed"
	TaskFailed      TaskStatus = "failed"
	TaskCancelled   TaskStatus = "cancelled"
	TaskInterrupted TaskStatus = "interrupted"
)

// RunStatus represents the execution state of an individual Pi subprocess attempt.
type RunStatus string

const (
	RunStarting RunStatus = "starting"
	RunRunning  RunStatus = "running"
	RunSettled  RunStatus = "settled"
	RunFailed   RunStatus = "failed"
	RunAborted  RunStatus = "aborted"
)

// MemoryScope defines ownership and visibility boundaries.
type MemoryScope string

const (
	ScopeEmployee MemoryScope = "employee"
	ScopeProject  MemoryScope = "project"
	ScopeTask     MemoryScope = "task"
	ScopeGlobal   MemoryScope = "global"
)

// VerificationStatus tracks the trust level of remembered experience.
type VerificationStatus string

const (
	VerificationCandidate VerificationStatus = "candidate"
	VerificationRecorded  VerificationStatus = "recorded" // automatic Bot experience; not independently verified
	VerificationValidated VerificationStatus = "validated"
	VerificationRejected  VerificationStatus = "rejected"
	VerificationStale     VerificationStatus = "stale"
)

// Employee is a persistent bot profile with specific role, level, model, and thinking configuration.
type Employee struct {
	ID                    string    `json:"id"`
	Name                  string    `json:"name"`
	Role                  string    `json:"role"` // e.g. "leader", "backend", "frontend", "reviewer"
	Avatar                string    `json:"avatar"`
	TaskLevel             string    `json:"task_level"`               // e.g. "senior", "mid", "junior"
	ProviderID            string    `json:"provider_id"`              // provider name in Pi models.json or CPA gateway
	ModelID               string    `json:"model_id"`                 // model identifier
	Disabled              bool      `json:"-"`                        // explicit local opt-out, independent of model configuration
	ThinkingLevel         string    `json:"thinking_level"`           // off, minimal, low, medium, high, xhigh, max
	FastMode              bool      `json:"fast_mode"`                // OpenAI Responses priority tier (service_tier: "priority")
	Instructions          string    `json:"instructions"`             // system prompt guidance
	DispatchFocus         string    `json:"dispatch_focus,omitempty"` // coordinator-visible routing guidance, independent of private instructions
	FallbackProviderID    string    `json:"fallback_provider_id"`     // backup model of this same Bot; empty pair disables
	FallbackModelID       string    `json:"fallback_model_id"`        // used once per task after a provider/model failure
	FallbackThinkingLevel string    `json:"fallback_thinking_level"`
	FallbackFastMode      bool      `json:"fallback_fast_mode"` // GPT Fast mode for the fallback model only
	AutoCompact           bool      `json:"auto_compact"`
	CompactThreshold      int       `json:"compact_threshold"`
	ToolCapabilities      []string  `json:"tool_capabilities"` // nil preserves legacy defaults; empty disables all groups
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

const MaxDispatchFocusBytes = 480

// IsCoordinator identifies the reserved profile even if its display name or role was edited.
func (e *Employee) IsCoordinator() bool {
	if e == nil {
		return false
	}
	role := strings.TrimSpace(e.Role)
	return e.ID == "bot_leader" || strings.EqualFold(role, "leader") || strings.EqualFold(role, "coordinator")
}

// HasConfiguredModel checks the stored selection, not runtime or conversation defaults.
func (e *Employee) HasConfiguredModel() bool {
	if e == nil {
		return false
	}
	p, m := strings.TrimSpace(e.ProviderID), strings.TrimSpace(e.ModelID)
	return p != "" && m != "" && !(p == "default" && m == "claude-sonnet-4")
}

func (e *Employee) IsEnabled() bool {
	return e.HasConfiguredModel() && !e.Disabled
}

// HasFallbackModel reports a complete backup model that differs from the primary.
func (e *Employee) HasFallbackModel() bool {
	if e == nil {
		return false
	}
	p, m := strings.TrimSpace(e.FallbackProviderID), strings.TrimSpace(e.FallbackModelID)
	return p != "" && m != "" && (p != e.ProviderID || m != e.ModelID)
}

// Project represents a codebase work target.
type Project struct {
	ID                string        `json:"id"`
	Name              string        `json:"name"`
	RootPath          string        `json:"root_path"`
	Mode              ExecutionMode `json:"mode"`                // "direct" or "leader"
	DefaultEmployeeID string        `json:"default_employee_id"` // used when mode is direct
	LeaderEmployeeID  string        `json:"leader_employee_id"`  // used when mode is leader
	SettingsJSON      string        `json:"settings_json"`
	// Workspace is set only for verified remote targets; local projects keep RootPath.
	Workspace *WorkspaceRef `json:"workspace,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	// RootMissing is computed by the project list API, never persisted.
	RootMissing bool `json:"root_missing,omitempty"`
}

// HandoffContract holds versioned outcome data passed from an upstream task to downstream tasks.
type HandoffContract struct {
	SourceTaskID     string    `json:"source_task_id"`
	SourceEmployeeID string    `json:"source_employee_id"`
	CommitSHA        string    `json:"commit_sha,omitempty"`
	Summary          string    `json:"summary"`
	Headline         string    `json:"headline,omitempty"`          // one plain sentence (<=120 runes) from a member's settled reply
	APISpec          string    `json:"api_spec,omitempty"`          // endpoints, payload structures, status codes
	ChangedFiles     []string  `json:"changed_files,omitempty"`     // paths mutated
	TestEvidence     string    `json:"test_evidence,omitempty"`     // test run summary
	UnresolvedIssues string    `json:"unresolved_issues,omitempty"` // blockers or warnings for downstream
	Revision         int       `json:"revision"`
	CreatedAt        time.Time `json:"created_at"`
}

// Conversation is one project-chat thread. A project owns many; tasks reference one.
type Conversation struct {
	ID             string                    `json:"id"`
	ProjectID      string                    `json:"project_id"`
	LoopID         string                    `json:"loop_id,omitempty"`
	Forked         bool                      `json:"forked,omitempty"`
	ForkEmployeeID string                    `json:"fork_employee_id,omitempty"`
	Title          string                    `json:"title"`
	TitleSource    string                    `json:"title_source"` // "default" (from the first message) or "manual"
	Archived       bool                      `json:"archived"`
	ModelOverrides map[string]ModelSelection `json:"model_overrides,omitempty"`
	ModelRevision  int                       `json:"model_revision"`
	TurnCount      int                       `json:"turn_count"`   // root requests in this conversation
	ActiveCount    int                       `json:"active_count"` // pending/running tasks, including members
	CreatedAt      time.Time                 `json:"created_at"`
	UpdatedAt      time.Time                 `json:"updated_at"`
}

const TitleSourceDefault = "default"
const TitleSourceManual = "manual"

const ChannelProject = "project"
const ChannelDirect = "direct"

// TaskKindReview marks a review gate appended by the engine after implementation work.
const TaskKindReview = "review"

// LoopConfig is immutable, user-supplied acceptance criteria for a bounded task.
// WorkflowID selects a saved workflow at submission; Workflow is the frozen
// snapshot every round uses, so later edits never change a running Loop.
type LoopConfig struct {
	Criteria   string    `json:"criteria"`
	MaxRounds  int       `json:"max_rounds"`
	JobID      string    `json:"job_id"`
	Iteration  int       `json:"iteration"`
	WorkflowID string    `json:"workflow_id,omitempty"`
	Workflow   *Workflow `json:"workflow,omitempty"`
}

// WorkflowStep is one fixed step of a saved workflow: which Bot, one line of
// what it does, and which earlier steps it waits for. Details are left to the model.
type WorkflowStep struct {
	Key        string   `json:"key"`
	EmployeeID string   `json:"employee_id"`
	Title      string   `json:"title"`
	DependsOn  []string `json:"depends_on,omitempty"`
}

// Workflow is a global, reusable member DAG (not bound to one project). The
// Leader or a Loop runs it verbatim: members, steps and dependencies are fixed.
type Workflow struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"` // when to use it; shown to the Leader
	Steps       []WorkflowStep `json:"steps"`
	Revision    int            `json:"revision"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// Task represents a durable unit of engineering work.
type Task struct {
	Persist            bool             `json:"persist,omitempty"`
	PlanFirst          bool             `json:"plan_first,omitempty"`
	PlanState          string           `json:"plan_state,omitempty"`
	ID                 string           `json:"id"`
	ProjectID          string           `json:"project_id"`
	ParentID           string           `json:"parent_id,omitempty"` // empty if root task
	Title              string           `json:"title"`
	Description        string           `json:"description"`
	AssignedEmployeeID string           `json:"assigned_employee_id"`
	Mode               ExecutionMode    `json:"mode"`
	Channel            string           `json:"channel"`                   // project chat or a direct Bot conversation
	ConversationID     string           `json:"conversation_id,omitempty"` // project-chat thread; children inherit it, direct tasks have none
	Kind               string           `json:"kind,omitempty"`            // "" for normal work; TaskKindReview for an engine-appended review gate
	ReadOnly           bool             `json:"read_only,omitempty"`       // task-level read-only downgrade (forbids file writes, shell, plugins/MCP, memory/skill writes)
	Loop               *LoopConfig      `json:"loop,omitempty"`
	Status             TaskStatus       `json:"status"`
	ResultSummary      string           `json:"result_summary,omitempty"`
	ResultCommitSHA    string           `json:"result_commit_sha,omitempty"`
	Handoff            *HandoffContract `json:"handoff,omitempty"`
	// InputHandoff is an immutable snapshot captured before dispatch; Handoff is output only.
	InputHandoff      *HandoffContract `json:"input_handoff,omitempty"`
	InputVersion      int              `json:"input_version"`
	DependencyTaskIDs []string         `json:"dependency_task_ids,omitempty"`
	Control           *TaskControl     `json:"control,omitempty"`
	RunID             string           `json:"run_id,omitempty"`
	Phase             string           `json:"phase,omitempty"`
	SteerAfterTurn    bool             `json:"steer_after_turn,omitempty"` // always false now: Antigravity takes mid-turn steering too; kept for older clients
	Attachments       []Attachment     `json:"attachments"`
	AttachmentIDs     []string         `json:"-"` // creation-only, transactionally consumed

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TaskControl is user-owned operational state, never a model permission grant.
type TaskControl struct {
	TaskID          string `json:"task_id"`
	Revision        int    `json:"revision"`
	UserInterrupted bool   `json:"user_interrupted"`
	DispatchPaused  bool   `json:"dispatch_paused"`
	Reason          string `json:"reason,omitempty"`
	BlockedBy       string `json:"blocked_by,omitempty"`
	RetryOf         string `json:"retry_of,omitempty"`
	ReplacementID   string `json:"replacement_task_id,omitempty"`
}

// PiFailure is a bounded, allowlisted diagnosis, not an upstream error payload.
type PiFailure struct {
	Source string `json:"source"`
	Code   string `json:"code"`
	Kind   string `json:"kind,omitempty"`
	Detail string `json:"detail,omitempty"`
	Status int    `json:"status,omitempty"`
	// ResetSeconds: provider-stated quota/rate-limit reset delay, when known.
	ResetSeconds int `json:"reset_seconds,omitempty"`
}

// The one typed failure that may keep an exact captured reply: Pi delivered
// an oversized terminal record and exited without its settle receipt.
const (
	PiFailureSourceTransport     = "transport"
	PiFailureCodeRecordTooLarge  = "stdout_record_too_large"
	PiFailureDetailSettleMissing = "settle_receipt_missing"
)

// UnconfirmedCompletion reports whether f is that failure. It is never a
// verified completion and must not release dependencies.
func (f *PiFailure) UnconfirmedCompletion() bool {
	return f != nil && f.Source == PiFailureSourceTransport && f.Code == PiFailureCodeRecordTooLarge && f.Detail == PiFailureDetailSettleMissing
}

// Run records one specific Pi execution attempt for a task.
type Run struct {
	ID                string     `json:"id"`
	TaskID            string     `json:"task_id"`
	EmployeeID        string     `json:"employee_id"`
	ModelID           string     `json:"model_id"`
	ThinkingLevel     string     `json:"thinking_level"`
	EffectiveModel    string     `json:"effective_model"`    // confirmed via get_state
	EffectiveThinking string     `json:"effective_thinking"` // confirmed via get_state (e.g. clamped to off)
	Status            RunStatus  `json:"status"`
	InputPrompt       string     `json:"input_prompt"`
	ErrorMessage      string     `json:"error_message,omitempty"`
	ExitCode          int        `json:"exit_code"`
	StartedAt         time.Time  `json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
}

// MemoryMatch describes retrieval, never verification or adoption.
type MemoryMatch struct {
	Method       string   `json:"method"`
	Fields       []string `json:"fields"`
	MatchedTerms []string `json:"matched_terms"`
}

type MemoryPinTier string

const (
	MemoryPinNone    MemoryPinTier = ""
	MemoryPinTitle   MemoryPinTier = "title"
	MemoryPinSummary MemoryPinTier = "summary"
)

// MemoryEntry represents a scoped knowledge record (role experience, project facts, or task context).
type MemoryEntry struct {
	Summary           string             `json:"summary"`
	PinTier           MemoryPinTier      `json:"pin_tier"`
	ID                string             `json:"id"`
	EmployeeID        string             `json:"employee_id,omitempty"` // populated when scope is employee
	ProjectID         string             `json:"project_id,omitempty"`  // populated when scope is project
	TaskID            string             `json:"task_id,omitempty"`
	Source            string             `json:"source,omitempty"`
	SourceTaskID      string             `json:"source_task_id,omitempty"`
	ConversationID    string             `json:"conversation_id,omitempty"`
	Evidence          string             `json:"evidence,omitempty"`
	SourceEnvironment string             `json:"source_environment,omitempty"` // Go-derived execution identity; empty means unknown
	ReplacesID        string             `json:"replaces_id,omitempty"`
	ExpectedRevision  int                `json:"-"` // write-only CAS for a newly requested replacement
	Aliases           []string           `json:"aliases,omitempty"`
	Retrieval         *MemoryMatch       `json:"retrieval,omitempty"` // per-query only, not persisted
	ContentKey        string             `json:"content_key,omitempty"`
	Scope             MemoryScope        `json:"scope"`
	Kind              string             `json:"kind"`
	Title             string             `json:"title"`
	Content           string             `json:"content"`
	Verification      VerificationStatus `json:"verification"`
	Revision          int                `json:"revision"`
	AccessCount       int                `json:"access_count,omitempty"`
	LastAccessedAt    *time.Time         `json:"last_accessed_at,omitempty"`
	HelpfulCount      int                `json:"helpful_count,omitempty"` // user "useful" feedback; a ranking tie-break only
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

// Event records an observable action or state change for UI streaming and auditing.
type Event struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"task_id"`
	RunID     string    `json:"run_id,omitempty"`
	Type      string    `json:"type"`
	Payload   string    `json:"payload"`
	CreatedAt time.Time `json:"created_at"`
}

// InputReference pins the exact immutable revision selected for a run. Run.InputPrompt
// stores these references, not a copy of potentially sensitive task text or documents.
type InputReference struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision int    `json:"revision"`
}

// Skill is a validated local documentation skill, never executable model-supplied code.
type Skill struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	EmployeeID  string    `json:"employee_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Body        string    `json:"body,omitempty"`
	Revision    int       `json:"revision"`
	Active      bool      `json:"active"`
	Builtin     bool      `json:"builtin,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NewID creates a collision-resistant random string with a descriptive prefix.
func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b))
}
