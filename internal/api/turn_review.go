package api

import (
	"bytes"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"botsteam/internal/core"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
	"botsteam/internal/store"
)

type reviewAuthor struct {
	TaskID     string          `json:"task_id"`
	EmployeeID string          `json:"employee_id"`
	Status     core.TaskStatus `json:"status"`
	Source     string          `json:"source"`
}
type reviewFile struct {
	gitref.ChangeSummary
	Authors         []reviewAuthor `json:"authors"`
	MultipleAuthors bool           `json:"multiple_authors"`
	HasRunning      bool           `json:"has_running"`
	HasUnfinished   bool           `json:"has_unfinished"`
	Baseline        string         `json:"baseline"`
	ReviewVersion   string         `json:"review_version,omitempty"`
	StatsKnown      bool           `json:"stats_known"`
	Truncated       bool           `json:"truncated"`
	Binary          bool           `json:"binary"`
}

type turnReview struct {
	TaskID              string          `json:"task_id"`
	ProjectID           string          `json:"project_id"`
	Status              core.TaskStatus `json:"status"`
	Running             bool            `json:"running"`
	Baseline            string          `json:"baseline"`
	Reason              string          `json:"reason,omitempty"`
	Files               []*reviewFile   `json:"files"`
	Incomplete          bool            `json:"incomplete"`
	ShellUntracked      bool            `json:"shell_untracked"`
	root, before, after string
	historical          bool
}

func (s *Server) reviewTasks(w http.ResponseWriter, r *http.Request) []core.Task {
	tasks, err := s.store.TurnTasks(r.Context(), r.PathValue("id"), r.URL.Query().Get("project_id"))
	if err != nil {
		writeError(w, 500, "cannot read turn")
		return nil
	}
	if len(tasks) == 0 {
		writeError(w, 404, "turn not found in project")
		return nil
	}
	return tasks
}

func (s *Server) reviewBase(r *http.Request, t core.Task) turnReview {
	ctx := r.Context()
	v := turnReview{TaskID: t.ID, ProjectID: t.ProjectID, Status: t.Status, Running: !store.Terminal(t.Status), Baseline: "write_patch", Files: []*reviewFile{}}
	p, err := s.runtimeProject(ctx, t.ProjectID)
	switch {
	case err != nil || p == nil || core.IsDirectorylessProject(p):
		v.Reason = "workspace_unavailable"
	case remoteProject(p):
		v.Reason = "ssh"
	default:
		if s.engine != nil {
			v.root, v.historical, err = s.engine.ReviewRoot(ctx, t)
		}
		if err == nil && v.root == "" {
			v.root, err = s.projectRoot(r, t.ProjectID)
		}
		if v.historical {
			v.Reason = "workspace_changed"
		}
		if err != nil {
			v.Reason = "workspace_unavailable"
		} else if !gitref.IsGitWorkTree(ctx, v.root) {
			v.Reason = "not_git_repository"
		} else if v.Running {
			v.Reason = "turn_running"
		} else {
			v.before, v.after, err = gitref.ReviewTrees(ctx, v.root, t.ID)
			if err != nil {
				v.Reason = "snapshot_unavailable"
			} else {
				v.Baseline = "turn_snapshot"
			}
		}
	}
	return v
}

func (s *Server) handleTurnReview(w http.ResponseWriter, r *http.Request) {
	tasks := s.reviewTasks(w, r)
	if len(tasks) == 0 {
		return
	}
	v := s.reviewBase(r, tasks[0])
	ctx := r.Context()
	files := map[string]*reviewFile{}
	file := func(path string) *reviewFile {
		if !validTurnPatchPath(path) {
			v.Incomplete = true
			return nil
		}
		if f := files[path]; f != nil {
			return f
		}
		f := &reviewFile{ChangeSummary: gitref.ChangeSummary{Path: path, Status: "recorded"}, Baseline: "write_patch", Authors: []reviewAuthor{}}
		files[path] = f
		v.Files = append(v.Files, f)
		return f
	}
	if v.Baseline == "turn_snapshot" {
		changes, err := gitref.ReviewChanges(ctx, v.root, v.before, v.after)
		if err != nil {
			v.Baseline = "write_patch"
			v.Reason = "snapshot_diff_unavailable"
			v.Incomplete = true
		} else {
			sizes := gitref.ReviewBlobSizes(ctx, v.root, changes)
			for _, c := range changes {
				if f := file(c.Path); f != nil {
					f.ChangeSummary = c.ChangeSummary
					f.Baseline = v.Baseline
					f.Binary = c.Binary
					f.StatsKnown = !c.Binary
					f.Truncated = c.Additions+c.Deletions > maxDiffEdits
					if !f.Truncated && !f.Binary {
						f.ReviewVersion = snapshotReviewVersion(c, sizes)
					}
				}
			}
		}
	}
	authors := map[string]reviewAuthor{}
	add := func(path, id, source string) *reviewFile {
		a, ok := authors[id]
		if !ok {
			return nil
		}
		f := file(path)
		if f == nil {
			return nil
		}
		a.Source = source
		for i, old := range f.Authors {
			if old.TaskID == id {
				if source == "tool_event" {
					f.Authors[i] = a
				}
				return f
			}
			if old.EmployeeID != a.EmployeeID {
				f.MultipleAuthors = true
			}
		}
		f.Authors = append(f.Authors, a)
		f.HasRunning = f.HasRunning || a.Status == core.TaskRunning
		f.HasUnfinished = f.HasUnfinished || a.Status != core.TaskCompleted
		return f
	}
	for _, t := range tasks {
		authors[t.ID] = reviewAuthor{TaskID: t.ID, EmployeeID: t.AssignedEmployeeID, Status: t.Status}
		v.Running = v.Running || !store.Terminal(t.Status)
		if v.Baseline == "write_patch" && strings.Contains(t.Handoff.TestEvidence, "any file effects from shell are not tracked") {
			v.ShellUntracked = true
			v.Incomplete = true
		}
		for _, p := range t.Handoff.ChangedFiles {
			add(p, t.ID, "handoff")
		}
	}
	events, more, err := s.store.TurnToolEvents(ctx, tasks[0], true)
	if err != nil {
		writeError(w, 500, "cannot read writes")
		return
	}
	v.Incomplete = v.Incomplete || more
	slices.Reverse(events)
	pending := map[[3]string]string{}
	unknown := map[string]bool{}
	writes := map[string][]reviewWrite{}
	unconfirmed := false
	for _, e := range events {
		k := [3]string{e.TaskID, e.RunID, e.CallID}
		if e.Kind == "tool_execution_start" {
			if e.CallID != "" {
				pending[k] = e.Args.Path
			}
			continue
		}
		path := e.Args.Path
		if path == "" {
			path = pending[k]
		}
		delete(pending, k)
		unconfirmed = unconfirmed || e.Unconfirmed
		if e.IsError || e.Unconfirmed {
			continue
		}
		paths := e.ChangedPaths
		if len(paths) == 0 {
			paths = []string{path}
		}
		for _, p := range paths {
			p = filepath.Clean(p)
			if filepath.IsAbs(p) && v.root != "" {
				p, _ = filepath.Rel(v.root, p)
			}
			p = filepath.ToSlash(p)
			f := add(p, e.TaskID, "tool_event")
			if f == nil || f.Baseline != "write_patch" {
				continue
			}
			if e.Changes == nil || len(paths) != 1 || e.Changes.Added < 0 || e.Changes.Removed < 0 {
				unknown[p] = true
				f.StatsKnown = false
				continue
			}
			writes[p] = append(writes[p], reviewWrite{e.ID, e.RunID, e.TaskID, e.Tool, e.At, e.Changes.Added, e.Changes.Removed})
			f.Additions += e.Changes.Added
			f.Deletions += e.Changes.Removed
			f.StatsKnown = !unknown[p] && !more
			f.Truncated = f.Additions+f.Deletions > maxDiffEdits
		}
	}
	if v.Incomplete {
		for _, f := range v.Files {
			f.ReviewVersion = ""
		}
	} else if !unconfirmed && len(pending) == 0 && len(writes) != 0 {
		s.patchReviewVersions(ctx, tasks, files, writes)
	}
	slices.SortFunc(v.Files, func(a, b *reviewFile) int { return strings.Compare(a.Path, b.Path) })
	writeJSON(w, 200, v)
}

type reviewDetail struct {
	fileDiff
	TaskID         string      `json:"task_id"`
	ProjectID      string      `json:"project_id"`
	Drifted        *bool       `json:"drifted"`
	Reason         string      `json:"reason,omitempty"`
	Operations     []turnPatch `json:"operations"`
	OmittedEarlier bool        `json:"omitted_earlier"`
}

func (s *Server) handleTurnReviewFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := q.Get("path")
	if !validTurnPatchPath(path) {
		writeError(w, 400, "invalid file path")
		return
	}
	tasks := s.reviewTasks(w, r)
	if len(tasks) == 0 {
		return
	}
	v := s.reviewBase(r, tasks[0])
	ctx := r.Context()
	out := reviewDetail{fileDiff: fileDiff{Path: path, Baseline: "write_patch", Status: "recorded"}, TaskID: v.TaskID, ProjectID: v.ProjectID, Reason: v.Reason, Operations: []turnPatch{}}
	if v.Baseline == "turn_snapshot" && q.Get("baseline") != "write_patch" {
		if s.allowedFile(v.root, path) != nil || permissions.ClassifyPath(path) != permissions.PathNormal || privatePath.MatchString(path) {
			out.Reason = "private"
		} else {
			base, tracked, be := gitref.ReadReviewBlob(ctx, v.root, v.before, path, maxFileBytes)
			after, exists, ae := gitref.ReadReviewBlob(ctx, v.root, v.after, path, maxFileBytes)
			if (be != nil && !errors.Is(be, gitref.ErrTooLarge)) || (ae != nil && !errors.Is(ae, gitref.ErrTooLarge)) {
				writeError(w, 503, "cannot read turn snapshot")
				return
			}
			if tracked || exists {
				d, err := buildFileDiff(path, after, exists, ae != nil, base, tracked, be != nil)
				if err != nil {
					writeError(w, 503, "cannot compare turn snapshot")
					return
				}
				if d.Status != "unchanged" {
					out.fileDiff = *d
					out.Baseline = "turn_snapshot"
					if credentialLine.MatchString(d.Diff) || auditSecret(d.Diff) {
						out.Diff = ""
						out.Reason = "private"
					}
					if ae == nil && !v.historical {
						if live, ok, err := readWorkingFile(v.root, path); err == nil {
							changed := ok != exists || !bytes.Equal(live, after)
							out.Drifted = &changed
						}
					}
					writeJSON(w, 200, out)
					return
				}
			}
		}
	}
	keys := make([]any, 0, len(tasks))
	for _, t := range tasks {
		keys = append(keys, patchKey(v.ProjectID, t.ID, path))
	}
	var err error
	out.Operations, out.OmittedEarlier, err = s.readTurnPatches(keys)
	if err != nil {
		writeError(w, 503, "historical receipts unavailable")
		return
	}
	for _, op := range out.Operations {
		if op.Reason == "limit" {
			out.Truncated = true
		}
		for _, l := range op.Lines {
			if l.Kind == "+" {
				out.Additions++
			} else if l.Kind == "-" {
				out.Deletions++
			}
		}
	}
	if len(out.Operations) == 0 && out.Reason == "" {
		out.Reason = "receipts_unavailable"
	}
	writeJSON(w, 200, out)
}
