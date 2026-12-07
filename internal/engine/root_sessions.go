package engine

import (
	"context"
	"os"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// Root chat history belongs to a Bot within its conversation (project chat and
// Fork branches) or project (legacy standalone Direct chat). Provider, model and reasoning are per-Run
// settings: switching them continues the same Pi history instead of opening a
// separate model-scoped one. Member work items keep their exact configuration.
func conversationSessionKey(conversationID, employeeID string) string {
	return "c-" + shortHash("bot", conversationID, employeeID)
}

func directSessionKey(p *core.Project, projectID, employeeID string) string {
	parts := []string{"bot", projectID, employeeID}
	if core.IsDirectorylessProject(p) {
		parts = append(parts, core.DirectorylessSessionGeneration(p))
	}
	return "d-" + shortHash(parts...)
}

func rootSessionKey(t *core.Task, p *core.Project, employeeID string) string {
	if t.Channel == core.ChannelDirect && t.ConversationID == "" {
		return directSessionKey(p, t.ProjectID, employeeID)
	}
	return conversationSessionKey(t.ConversationID, employeeID)
}

// Forks use the existing conversation-scoped scheduler/history path, never the
// project+Bot slot used by the legacy Direct main chat.
func forkThreadKey(conversationID, employeeID string, ssh bool) string {
	key := conversationSessionKey(conversationID, employeeID)
	if ssh {
		return "ssh-" + key
	}
	return key
}

// Earlier releases named root histories per Provider/model. They are read-only
// migration sources and are never deleted or written by a new turn.
func legacyRootSessionKey(t *core.Task, p *core.Project, employeeID, providerID, modelID string) string {
	if t.Channel == core.ChannelDirect {
		parts := []string{t.ProjectID, employeeID, providerID, modelID}
		if core.IsDirectorylessProject(p) {
			parts = append(parts, core.DirectorylessSessionGeneration(p))
		}
		return "d-" + shortHash(parts...)
	}
	return "c-" + shortHash(t.ConversationID, employeeID, providerID, modelID)
}

// findRootHistory locates the persisted Pi history whose checkpoint names the
// settled root task `owner`. The Bot-scoped location wins; otherwise legacy
// model-scoped locations are probed using the Provider/models that task could
// actually have used (its snapshot, recorded Runs, the Bot and the catalog).
func (e *Engine) findRootHistory(ctx context.Context, namespace string, owner *core.Task, p *core.Project, emp *core.Employee) (sessionPlan, bool, error) {
	matches := func(plan sessionPlan) bool {
		return plan.marker.TaskID == owner.ID && plan.file != "" && plan.kind == sessionDelegated
	}
	if plan := e.loadPlan(namespace+rootSessionKey(owner, p, emp.ID), false, owner, false); matches(plan) {
		return plan, true, nil
	}
	providers, models := orderedSet{}, orderedSet{}
	providers.add(emp.ProviderID)
	models.add(emp.ModelID)
	if owner.ParentID == "" && owner.Channel == core.ChannelProject && owner.ConversationID != "" {
		selection, err := e.store.TaskModelSelection(ctx, owner.ID)
		if err != nil {
			return sessionPlan{}, false, err
		}
		if selection != nil {
			providers.add(selection.ProviderID)
			models.add(selection.ModelID)
		}
	}
	used, err := e.store.TaskRunModels(ctx, owner.ID)
	if err != nil {
		return sessionPlan{}, false, err
	}
	for _, model := range used {
		models.add(model)
	}
	var pairs [][2]string
	if catalog, err := piruntime.ListModels(e.opts.AgentDir); err == nil {
		for _, model := range catalog {
			providers.add(model.Provider)
			pairs = append(pairs, [2]string{model.Provider, model.ID})
		}
	}
	for _, provider := range providers.items {
		for _, model := range models.items {
			pairs = append(pairs, [2]string{provider, model})
		}
	}
	seen := map[string]bool{}
	var best sessionPlan
	var bestAt time.Time
	found := false
	for _, pair := range pairs {
		if pair[0] == "" || pair[1] == "" {
			continue
		}
		key := namespace + legacyRootSessionKey(owner, p, emp.ID, pair[0], pair[1])
		if seen[key] {
			continue
		}
		seen[key] = true
		plan := e.loadPlan(key, false, owner, false)
		if !matches(plan) {
			continue
		}
		// A yielded turn resumed after a model change can checkpoint the same task
		// in two legacy locations; the most recently written one is current.
		at := checkpointTime(plan)
		if !found || at.After(bestAt) {
			best, bestAt, found = plan, at, true
		}
	}
	return best, found, nil
}

func checkpointTime(plan sessionPlan) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, plan.marker.UpdatedAt)
	if info, err := os.Stat(plan.file); err == nil && info.ModTime().After(at) {
		at = info.ModTime()
	}
	return at
}

type orderedSet struct {
	items []string
	seen  map[string]bool
}

func (s *orderedSet) add(v string) {
	if v == "" || s.seen[v] {
		return
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	s.seen[v] = true
	s.items = append(s.items, v)
}
