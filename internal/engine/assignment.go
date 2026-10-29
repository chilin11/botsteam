package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/core"
)

// WorkAssessment is a Leader assessment, not a capability benchmark or permission.
// Exact member selection stays with the Leader: role/focus cannot safely be inferred
// from a model's price, name or a keyword in the task. Old callers may omit it.
type WorkAssessment struct {
	Class     string `json:"work_class"`
	Reason    string `json:"selection_reason"`
	Escalates string `json:"escalates_task_id,omitempty"`
}

type assignmentContext struct {
	Assessment *WorkAssessment `json:"assessment"`
	Level      string          `json:"member_level"`
}

const escalationRequiredPrefix = "ESCALATION_REQUIRED:"

const gradingPolicy = `Task grading and member selection:
Before delegating, classify each task and supply assessment.work_class and a short, concrete selection_reason (scope/risk and role/focus/tool fit, not model price). Choose the lowest sufficient configured level AFTER matching specialty and tool_capabilities; these tool groups are availability, not permission grants. Level is a user-configured capability hint, not measured model ability or a file-type restriction. Never infer it from names/prices or change provider/model/thinking/concurrency. Honor the user's explicit member choice; do not silently reroute it.
- routine: clear goal and acceptance, established contract/pattern, bounded reversible changes and no material security/data/concurrency risk. PREFER a matching junior. Examples: normal UI/CRUD under an existing contract, docs, a localized reproducible bug or a specified test update. Small code size alone does not mean low risk. A simple question may be answered directly; do not create a team plan just to use a junior.
- standard: a bounded feature or module-local investigation within established architecture, with some implementation decisions. Prefer a matching mid, then an appropriate available member. A junior is suitable if the brief makes the uncertain decisions explicit and bounded.
- complex: unresolved architecture/requirements, material cross-component contract changes, authentication/security, destructive or production data/schema migration, concurrency/lifecycle correctness, or elusive cross-module root causes. Prefer a matching senior; use principal for system-wide tradeoffs. Routine CRUD without those risks stays routine. A senior may define a necessary contract first, then juniors implement independent routine parts; do not add a senior planning/review pass when the contract is already clear.
Do not assign all implementation to seniors by habit. If no suitable junior/mid exists, or a custom specialist/explicit user choice is a better fit, use the real available member and state that reason. A custom role is eligible by its actual focus, not a hard-coded job title. Never manufacture a Bot or modify its settings to fill a level.
Escalation is exceptional, not an automatic review of junior output. A delegated worker with a concrete capability bottleneck ends with first line ESCALATION_REQUIRED: followed by the exact unresolved decision/failing check, attempted approach, changed paths and actual evidence; it must not claim completion. Permission/auth/network/rate-limit/missing-tool failures, pending dependencies and user interruption are prerequisites to report, NOT capability escalation. Reuse unchanged evidence and do not send a second worker to implement the same scope concurrently.
Only after that worker has fully settled, use assessment.escalates_task_id with work_class=complex to assign ONE focused continuation from a junior/mid to a matching senior/principal. Go copies its persisted handoff; explain the remaining bottleneck in the brief, continue existing changes, and do not restart or repeat all tests. Do not list the incomplete source as a successful dependency. An escalated continuation cannot escalate again; report remaining blockers. Resolve/replan genuinely blocked downstream work only after a successful continuation; never bypass failed dependencies or user stops.
`

func singlePlanIdentity(memberID, title, description string, h *core.HandoffContract, deps []string, a *WorkAssessment) (string, string) {
	request := struct {
		MemberID, Title, Description string
		Handoff                      *core.HandoffContract
		Dependencies                 []string
		Assessment                   *WorkAssessment
	}{memberID, title, description, h, deps, a}
	raw, _ := json.Marshal(request)
	digest := sha256.Sum256(raw)
	hash := fmt.Sprintf("%x", digest[:])
	return "single-" + hash[:32], hash
}

func (a *WorkAssessment) validate() error {
	if a == nil {
		return nil // compatibility for existing API clients and persisted sessions
	}
	if a.Class != "routine" && a.Class != "standard" && a.Class != "complex" {
		return errors.New("assessment.work_class must be routine, standard or complex")
	}
	if strings.TrimSpace(a.Reason) == "" || len(a.Reason) > 1024 || len(a.Escalates) > 128 {
		return errors.New("assessment needs a bounded selection_reason (1–1024 bytes) and source task ID")
	}
	if a.Escalates != "" && a.Class != "complex" {
		return errors.New("capability escalation must use work_class=complex")
	}
	return nil
}

func needsCapabilityEscalation(task *core.Task, summary string) bool {
	return task.ParentID != "" && task.Kind != core.TaskKindReview && strings.HasPrefix(strings.TrimSpace(summary), escalationRequiredPrefix)
}

// Existing team_plan events are the durable audit log, including assessed single
// delegations. No new scheduler, task status, configuration, or DB schema is needed.
func (e *Engine) planNodes(ctx context.Context, parentID string) ([]PlanNode, error) {
	if parentID == "" {
		return nil, nil
	}
	plans, err := e.store.TaskPlans(ctx, parentID)
	if err != nil {
		return nil, err
	}
	var nodes []PlanNode
	for _, raw := range plans {
		var plan PlanReceipt
		if err := json.Unmarshal([]byte(raw), &plan); err != nil {
			return nil, fmt.Errorf("invalid persisted assignment plan: %w", err)
		}
		nodes = append(nodes, plan.Tasks...)
	}
	return nodes, nil
}

func (e *Engine) taskAssignment(ctx context.Context, task *core.Task) (*assignmentContext, error) {
	nodes, err := e.planNodes(ctx, task.ParentID)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		if node.TaskID == task.ID && node.Assessment != nil {
			return &assignmentContext{Assessment: node.Assessment, Level: node.Level}, nil
		}
	}
	return nil, nil
}

// Called under Engine.mu before children are committed. All assessed delegation
// paths share this guard, so changing plan_id cannot reset the escalation budget.
func (e *Engine) assessmentHandoff(ctx context.Context, parent *core.Task, target *core.Employee, a *WorkAssessment, seen map[string]bool) (*core.HandoffContract, error) {
	if err := a.validate(); err != nil {
		return nil, err
	}
	if a == nil || a.Escalates == "" {
		return nil, nil
	}
	if seen[a.Escalates] {
		return nil, errors.New("only one continuation may escalate a source task")
	}
	source, err := e.store.GetTask(ctx, a.Escalates)
	if err != nil {
		return nil, err
	}
	if source == nil || source.ProjectID != parent.ProjectID || source.ParentID != parent.ID || source.Kind == core.TaskKindReview {
		return nil, errors.New("escalation source must be a worker sibling in this Leader turn")
	}
	if source.Status != core.TaskFailed || !needsCapabilityEscalation(source, source.ResultSummary) || e.jobs[source.ID] != nil {
		return nil, errors.New("escalation needs a fully settled ESCALATION_REQUIRED delivery, not running work or an execution/environment failure")
	}
	if c := source.Control; c != nil && (c.UserInterrupted || c.DispatchPaused || c.BlockedBy != "" || c.ReplacementID != "") {
		return nil, errors.New("cannot escalate interrupted, blocked or replaced work")
	}
	nodes, err := e.planNodes(ctx, parent.ID)
	if err != nil {
		return nil, err
	}
	level := ""
	for _, node := range nodes {
		if node.Assessment != nil && node.Assessment.Escalates == source.ID {
			return nil, errors.New("source task already has its one escalation continuation")
		}
		if node.TaskID == source.ID {
			if node.Assessment != nil && node.Assessment.Escalates != "" {
				return nil, errors.New("an escalation continuation cannot escalate again")
			}
			level = node.Level
		}
	}
	if level == "" { // legacy source without a dispatch-level snapshot
		member, err := e.store.GetEmployee(ctx, source.AssignedEmployeeID)
		if err != nil {
			return nil, err
		}
		if member != nil {
			level = member.TaskLevel
		}
	}
	if (level != "junior" && level != "mid") || (target.TaskLevel != "senior" && target.TaskLevel != "principal") || target.ID == source.AssignedEmployeeID {
		return nil, errors.New("one capability escalation is supported from junior/mid to a different senior/principal; otherwise report the blocker")
	}
	if source.Handoff == nil {
		return nil, errors.New("escalation source has no persisted handoff")
	}
	seen[source.ID] = true
	return source.Handoff, nil
}
