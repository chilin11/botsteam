package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"botsteam/internal/core"
)

// ListSkills returns all skills for the specified project and employee.
func (e *Engine) ListSkills(ctx context.Context, projectID, employeeID string) (any, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, errors.New("project_id required")
	}
	if employeeID == "" {
		return e.store.ListProjectSkills(ctx, projectID)
	}
	return e.store.ListSkills(ctx, projectID, employeeID)
}

// RuntimeTool handles in-turn model calls routed via Go HTTP bridge.
// Caller task identity is authoritative; models cannot impersonate other projects or bots.
func (e *Engine) RuntimeTool(ctx context.Context, taskID, name string, args json.RawMessage) (any, error) {
	if taskID == "" {
		return nil, errors.New("task_id required")
	}
	t, err := e.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, fmt.Errorf("task %s not found", taskID)
	}

	switch name {
	case "team_list":
		return e.teamDirectory(ctx, t)
	case "delegate_tasks":
		var plan DelegationPlan
		if err := decodeArgs(args, &plan); err != nil {
			return nil, err
		}
		return e.DelegatePlan(ctx, t.ID, plan)
	case "workflow_list":
		return e.workflowList(ctx, t)
	case "workflow_run":
		return e.workflowRun(ctx, t, args)
	case "memory_search":
		return e.recallMemory(ctx, t, args)
	case "memory_save":
		return e.proposeMemory(ctx, t, args)
	case "memory_forget":
		return e.forgetMemory(ctx, t, args)
	case "task_history":
		return e.recallHistory(ctx, t, args)

	case "skill_list":
		var req struct {
			Query string `json:"query"`
		}
		if err := decodeArgs(args, &req); err != nil {
			return nil, err
		}
		return e.store.SearchSkills(ctx, t.ProjectID, t.AssignedEmployeeID, req.Query)

	case "skill_save":
		var req struct {
			Name             string `json:"name"`
			Description      string `json:"description"`
			Body             string `json:"body"`
			ExpectedRevision int    `json:"expected_revision"`
		}
		if err := decodeArgs(args, &req); err != nil {
			return nil, err
		}
		skill := &core.Skill{
			ProjectID:   t.ProjectID,
			EmployeeID:  t.AssignedEmployeeID,
			Name:        req.Name,
			Description: req.Description,
			Body:        req.Body,
			Revision:    req.ExpectedRevision,
			Active:      true,
		}
		if err := e.store.SaveRuntimeSkill(ctx, skill); err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":          true,
			"id":          skill.ID,
			"name":        skill.Name,
			"revision":    skill.Revision,
			"description": skill.Description,
			"active":      skill.Active,
		}, nil

	case "skill_read":
		var req struct {
			ID string `json:"id"`
		}
		if err := decodeArgs(args, &req); err != nil {
			return nil, err
		}
		skill, err := e.store.GetSkill(ctx, t.ProjectID, t.AssignedEmployeeID, req.ID)
		if err != nil {
			return nil, err
		}
		if skill == nil {
			return nil, fmt.Errorf("skill %s not found", req.ID)
		}
		return map[string]any{
			"id":          skill.ID,
			"name":        skill.Name,
			"description": skill.Description,
			"body":        skill.Body,
			"revision":    skill.Revision,
			"builtin":     skill.Builtin,
		}, nil

	case "delegate_task":
		emp, err := e.store.GetEmployee(ctx, t.AssignedEmployeeID)
		if err != nil {
			return nil, err
		}
		if emp == nil || emp.Role != "leader" {
			return nil, errors.New("only Leader bot can delegate tasks")
		}
		project, err := e.store.GetProject(ctx, t.ProjectID)
		if err != nil {
			return nil, err
		}
		if project == nil || t.Mode != core.ModeLeader || t.AssignedEmployeeID != project.LeaderEmployeeID {
			return nil, errors.New("delegation requires the project's team collaboration mode")
		}
		var req struct {
			AssignedEmployeeID string                `json:"assigned_employee_id"`
			Title              string                `json:"title"`
			Description        string                `json:"description"`
			Acceptance         string                `json:"acceptance,omitempty"`
			Handoff            *core.HandoffContract `json:"handoff,omitempty"`
			DependencyTaskIDs  []string              `json:"dependency_task_ids,omitempty"`
			Assessment         *WorkAssessment       `json:"assessment,omitempty"`
		}
		if err := decodeArgs(args, &req); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.AssignedEmployeeID) == "" || strings.TrimSpace(req.Title) == "" {
			return nil, errors.New("assigned_employee_id and title required")
		}
		target, err := e.store.GetEmployee(ctx, req.AssignedEmployeeID)
		if err != nil {
			return nil, err
		}
		if target == nil {
			members, lookupErr := e.teamMembers(ctx)
			if lookupErr != nil {
				return nil, lookupErr
			}
			ids := make([]string, 0, len(members))
			for _, member := range members {
				ids = append(ids, member.ID+" ("+member.Name+")")
			}
			return nil, fmt.Errorf("target member %q not found; use the exact ID from team_list: %s", req.AssignedEmployeeID, strings.Join(ids, ", "))
		}
		if target.ID == t.AssignedEmployeeID || target.Role == "leader" {
			return nil, errors.New("delegate to a worker member, not a Leader; recursive delegation is disabled")
		}
		// Same persisted shape as delegate_tasks so the workbench shows acceptance separately.
		if acceptance := strings.TrimSpace(req.Acceptance); acceptance != "" {
			if len(acceptance) > 2048 {
				return nil, errors.New("acceptance must be at most 2048 bytes")
			}
			req.Description = strings.TrimRight(req.Description, "\n") + "\n\nAcceptance criteria:\n" + acceptance
		}
		child, err := e.delegateSubtask(ctx, t.ID, req.AssignedEmployeeID, req.Title, req.Description, req.Handoff, req.Assessment, req.DependencyTaskIDs...)
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"task_id":              child.ID,
			"parent_id":            child.ParentID,
			"assigned_employee_id": child.AssignedEmployeeID,
			"title":                child.Title,
			"status":               child.Status,
		}, nil

	case "task_result":
		var req struct {
			TaskID               string `json:"task_id"`
			QuestionAfterEventID int64  `json:"question_after_event_id,omitempty"`
		}
		if err := decodeArgs(args, &req); err != nil {
			return nil, err
		}
		child, err := e.store.GetTask(ctx, req.TaskID)
		if err != nil {
			return nil, err
		}
		if child == nil {
			return nil, fmt.Errorf("task %s not found", req.TaskID)
		}
		if child.ProjectID != t.ProjectID {
			return nil, errors.New("cannot inspect task from another project")
		}
		result := map[string]any{
			"task_id":        child.ID,
			"status":         child.Status,
			"result_summary": child.ResultSummary,
			"handoff":        child.Handoff,
			"control":        child.Control,
		}
		if child.ParentID == t.ID {
			page, err := e.questionDecisions(ctx, child.ID, req.QuestionAfterEventID)
			if err != nil {
				return nil, err
			}
			result["user_decisions"] = page.Decisions
			result["next_question_event_id"] = page.Next
			result["question_decisions_complete"] = page.Next == 0
			result["title"] = child.Title
			result["description"] = child.Description
			result["dependency_task_ids"] = child.DependencyTaskIDs
			result["input_handoff"] = child.InputHandoff
		}
		return result, nil

	case "context_compact":
		var req struct {
			Instructions string `json:"instructions"`
		}
		_ = decodeArgs(args, &req)
		res, err := e.CompactTask(ctx, taskID, req.Instructions)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":                     true,
			"summary":                res.Summary,
			"tokens_before":          res.TokensBefore,
			"estimated_tokens_after": res.EstimatedTokensAfter,
		}, nil

	default:
		return nil, fmt.Errorf("unknown runtime tool %q", name)
	}
}
