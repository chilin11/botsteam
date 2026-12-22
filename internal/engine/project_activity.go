package engine

import (
	"cmp"
	"maps"
	"slices"
)

// ProjectActivity is a sidebar signal, not a task view. Do not expose prompts,
// task/run IDs, profiles or history from other conversations in /api/status.
type ProjectActivity struct {
	State      string `json:"state"`
	EmployeeID string `json:"employee_id,omitempty"`
	Name       string `json:"name,omitempty"`
}

func (e *Engine) projectActivityLocked(j *job, approvals map[string]bool) ProjectActivity {
	a := ProjectActivity{State: "unknown"}
	if j.ctx.Err() != nil {
		return a
	}
	if j.admitted != nil {
		a.EmployeeID, a.Name = j.admitted.ID, j.admitted.Name
	}
	switch {
	case j.runID != "" && !j.questionsClosed && approvals[j.runID]:
		a.State = "waiting_approval"
	case !j.questionsClosed && j.phase == "waiting_input":
		a.State = "waiting_input"
	case j.phase == "waiting_dependency" || j.phase == "waiting_children":
		a.State = "waiting"
	case j.phase == "" || j.phase == "conversation_queue" || j.phase == "run_slot_queue":
		a.State = "queued"
	case !j.questionsClosed && j.phase == "starting":
		a.State = "starting"
	case !j.questionsClosed && j.phase == "compacting":
		a.State = "compacting"
	case !j.questionsClosed && e.activeRuns[j.taskID] != nil && (j.phase == "running" || j.phase == "saving_attachments"):
		a.State = "running"
	}
	return a
}

// LiveProjectActivity snapshots only registered jobs/compactions, not cleanup
// reservations. The legacy ID list and all project rows come from one snapshot;
// polling never needs to read each project's tasks, employees or event stream.
func (e *Engine) LiveProjectActivity(approvals map[string]bool) ([]string, map[string][]ProjectActivity) {
	byProject := make(map[string]map[ProjectActivity]struct{})
	add := func(id string, a ProjectActivity) {
		if id == "" {
			return
		}
		if byProject[id] == nil {
			byProject[id] = make(map[ProjectActivity]struct{})
		}
		byProject[id][a] = struct{}{}
	}
	e.mu.Lock()
	for _, j := range e.jobs {
		add(j.projectID, e.projectActivityLocked(j, approvals))
	}
	for _, c := range e.compactions {
		if c != nil && c.task != nil {
			add(c.task.ProjectID, ProjectActivity{State: "compacting"})
		}
	}
	e.mu.Unlock()
	ids := make([]string, 0, len(byProject))
	rows := make(map[string][]ProjectActivity, len(byProject))
	for id, group := range byProject {
		ids = append(ids, id)
		rows[id] = slices.SortedFunc(maps.Keys(group), func(a, b ProjectActivity) int {
			return cmp.Or(cmp.Compare(a.State, b.State), cmp.Compare(a.EmployeeID, b.EmployeeID), cmp.Compare(a.Name, b.Name))
		})
	}
	slices.Sort(ids)
	return ids, rows
}

func (e *Engine) LiveProjectIDs() []string {
	ids, _ := e.LiveProjectActivity(nil)
	return ids
}

// Working reports whether any task can make progress without the user. Tasks
// that wait for an answer, an approval, a dependency or a queue slot do not
// count: the work they wait for has its own job.
func (e *Engine) Working(approvals map[string]bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.compactions) > 0 {
		return true
	}
	for _, j := range e.jobs {
		switch e.projectActivityLocked(j, approvals).State {
		case "waiting_approval", "waiting_input", "waiting", "queued":
		default:
			return true
		}
	}
	return false
}
