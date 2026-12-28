package api

import (
	"context"
	"time"

	"botsteam/internal/core"
)

// Same precedence as an individual taskView: cleanup > approval > engine phase.
// Both shared overlays are collected once, not once per historical task.
func (s *Server) listTaskViews(ctx context.Context, project string, tasks []core.Task) error {
	if len(tasks) == 0 {
		return nil
	}
	cleanup, err := s.store.ProjectCleanupPhases(ctx, project)
	if err != nil {
		return err
	}
	states, err := s.store.ProjectPlans(ctx, project)
	if err != nil {
		return err
	}
	s.applyTaskViews(project, tasks, states, cleanup)
	return nil
}

func (s *Server) applyTaskViews(project string, tasks []core.Task, states, cleanup map[string]string) {
	now := time.Now()
	pending := make(map[string]bool)
	if s.services.Permissions != nil {
		for _, p := range s.services.Permissions.List(project) {
			if p.Status == "pending" && (p.ExpiresAt.IsZero() || now.Before(p.ExpiresAt)) {
				pending[p.TaskID] = true
			}
		}
	}
	for i := range tasks {
		t := &tasks[i]
		s.engine.TaskView(t)
		applyPlanState(t, states[t.ID])
		if pending[t.ID] {
			t.Phase = "waiting_approval"
		}
		if phase := cleanup[t.ID]; phase != "" {
			t.Phase = phase
		}
	}
}
