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

// SingleAssignment is the ordinary scope shared by HTTP and coordinator tools.
type SingleAssignment struct {
	AssignedEmployeeID string                `json:"assigned_employee_id"`
	Title              string                `json:"title"`
	Description        string                `json:"description"`
	Handoff            *core.HandoffContract `json:"handoff,omitempty"`
	ReadOnly           bool                  `json:"read_only,omitempty"`
}

func (e *Engine) AssignSubtask(ctx context.Context, parentID string, req SingleAssignment) (*core.Task, error) {
	return e.assignSubtask(ctx, parentID, req, nil)
}

func (e *Engine) assignSubtask(ctx context.Context, parentID string, req SingleAssignment, assessment *WorkAssessment, deps ...string) (*core.Task, error) {
	return e.delegateSubtaskMode(ctx, parentID, req.AssignedEmployeeID, req.Title, req.Description, req.Handoff, assessment, req.ReadOnly, deps...)
}

// WorkAssessment is a Leader assessment, not a capability benchmark or permission.
// Exact member selection stays with the Leader: role/focus cannot safely be inferred
// from a model's price, name or a keyword in the task. Old callers may omit it.
type WorkAssessment struct {
	Class         string   `json:"work_class"`
	Reason        string   `json:"selection_reason"`
	Escalates     string   `json:"escalates_task_id,omitempty"`
	RequiredTools []string `json:"required_tools,omitempty"` // Indispensable configured tool groups, not permission grants.
}

type assignmentContext struct {
	AssignedBy string          `json:"assigned_by,omitempty"`
	ReadOnly   bool            `json:"read_only,omitempty"`
	Assessment *WorkAssessment `json:"assessment,omitempty"`
	Level      string          `json:"member_level,omitempty"`
}

const escalationRequiredPrefix = "ESCALATION_REQUIRED:"

func singlePlanIdentity(memberID, title, description string, h *core.HandoffContract, deps []string, a *WorkAssessment, readOnly bool) (string, string) {
	request := struct {
		MemberID, Title, Description string
		Handoff                      *core.HandoffContract
		Dependencies                 []string
		Assessment                   *WorkAssessment
		ReadOnly                     bool `json:"read_only,omitempty"`
	}{memberID, title, description, h, deps, a, readOnly}
	raw, _ := json.Marshal(request)
	digest := sha256.Sum256(raw)
	hash := fmt.Sprintf("%x", digest[:])
	return "single-" + hash[:32], hash
}

func validateReadOnly(readOnly bool, a *WorkAssessment) error {
	if !readOnly || a == nil {
		return nil
	}
	for _, group := range a.RequiredTools {
		if group == "shell" {
			return errors.New("read_only task cannot require shell")
		}
	}
	return nil
}

func (a *WorkAssessment) validate() error {
	if a == nil {
		return nil // compatibility for existing API clients and persisted sessions
	}
	// Strict function-calling modes make models fill every optional field, e.g.
	// escalates_task_id ":none". Only a real task ID requests an escalation; a
	// placeholder means ordinary new work. A wrong real ID still fails below.
	if a.Escalates = strings.TrimSpace(a.Escalates); !strings.HasPrefix(a.Escalates, "task_") {
		a.Escalates = ""
	}
	if a.Class != "routine" && a.Class != "standard" && a.Class != "complex" {
		return errors.New("assessment.work_class must be routine, standard or complex")
	}
	if strings.TrimSpace(a.Reason) == "" || len(a.Reason) > 1024 || len(a.Escalates) > 128 {
		return errors.New("assessment needs a bounded selection_reason (1–1024 bytes) and source task ID")
	}
	if err := core.ValidateToolCapabilities(a.RequiredTools); err != nil {
		return err
	}
	for _, group := range a.RequiredTools {
		if group == "planning" || group == "review" {
			return fmt.Errorf("%s is not an execution tool group for ordinary delegated work", group)
		}
	}
	if a.Escalates != "" && a.Class != "complex" {
		return errors.New("escalates_task_id is only for continuing one settled ESCALATION_REQUIRED task with work_class=complex; omit it for new work")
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
	if task.ParentID == "" {
		return nil, nil
	}
	name, err := e.store.TaskAssignerName(ctx, task.ID)
	if err != nil {
		return nil, err
	}
	assignment := &assignmentContext{AssignedBy: name, ReadOnly: task.ReadOnly}
	nodes, err := e.planNodes(ctx, task.ParentID)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		if node.TaskID == task.ID && node.Assessment != nil {
			assignment.Assessment, assignment.Level = node.Assessment, node.Level
			return assignment, nil
		}
	}
	if name == "" && !task.ReadOnly {
		return nil, nil
	}
	return assignment, nil
}

// Called under Engine.mu before children are committed. All assessed delegation
// paths share this guard, so changing plan_id cannot reset the escalation budget.
func (e *Engine) assessmentHandoff(ctx context.Context, parent *core.Task, target *core.Employee, a *WorkAssessment, seen map[string]bool) (*core.HandoffContract, error) {
	if err := a.validate(); err != nil {
		return nil, err
	}
	// Native Antigravity tools are not governed by the BotsTeam tool groups.
	if a != nil && !target.IsACPEmployee() {
		for _, group := range a.RequiredTools {
			if !core.AllowsToolCapability(target.ToolCapabilities, group) {
				return nil, fmt.Errorf("%s lacks required tool group %q; check team_list and the task scope before assigning", target.Name, group)
			}
		}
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
		return nil, errors.New("escalation source must be a member task under the same parent")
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
