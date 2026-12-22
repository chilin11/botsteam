package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"botsteam/internal/ghpr"
	"botsteam/internal/gitref"
	"botsteam/internal/permissions"
)

// handlePullRequest shows the pull request of one chat (a project conversation or
// a Bot's direct chat; neither for a chat not started yet) and its checks. It runs
// the user's own gh, only for this request, and only reads. With logs=1 it also
// returns the end of the failed steps' logs, for handing back to the Bot.
func (s *Server) handlePullRequest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	projectID, conversationID, employeeID := q.Get("project_id"), q.Get("conversation_id"), q.Get("employee_id")
	if projectID == "" || conversationID != "" && employeeID != "" {
		writeError(w, 400, "project_id and at most one of conversation_id and employee_id required")
		return
	}
	none := func(reason, detail string) {
		writeJSON(w, 200, map[string]any{"found": false, "reason": reason, "detail": detail})
	}
	if _, remote := s.remoteFileProject(r, projectID); remote && !hasSelector(q) {
		none("remote_project", "")
		return
	}
	root, err := s.viewRoot(r, projectID)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if !gitref.IsGitWorkTree(r.Context(), root) {
		none("not_git_repository", "")
		return
	}
	url, branch, err := s.store.ChatPullRequest(r.Context(), projectID, conversationID, employeeID)
	if err != nil {
		writeError(w, 500, "could not read this chat")
		return
	}
	pr, err := findPullRequest(r.Context(), root, url, branch)
	if err != nil {
		reason, detail, _ := strings.Cut(err.Error(), "\n")
		none(reason, permissions.RedactAuditText(detail))
		return
	}
	if q.Get("logs") == "1" {
		// Logs go to a model: GitHub masks the repository's own secrets, this
		// also hides anything else that looks like one.
		ghpr.Logs(r.Context(), root, pr)
		for i := range pr.Checks {
			lines := strings.Split(pr.Checks[i].Log, "\n")
			for j, line := range lines {
				lines[j] = permissions.RedactAuditText(line)
			}
			pr.Checks[i].Log = strings.Join(lines, "\n")
		}
	}
	writeJSON(w, 200, map[string]any{"found": true, "pull_request": pr})
}

// The most specific link to this chat wins: the pull request its Bot created,
// then the branch its workspace became, then whatever the folder has checked out.
func findPullRequest(ctx context.Context, root, url, branch string) (*ghpr.PullRequest, error) {
	selectors := []string{}
	if repo, ok := ghpr.ParseURL(url); ok && gitref.HasRemoteHost(ctx, root, repo) {
		selectors = append(selectors, url)
	}
	if branch != "" {
		selectors = append(selectors, branch)
	}
	err := ghpr.ErrNone
	for _, selector := range append(selectors, "") {
		var pr *ghpr.PullRequest
		if pr, err = ghpr.Find(ctx, root, selector); err == nil {
			return pr, nil
		}
		if !errors.Is(err, ghpr.ErrNone) {
			break
		}
	}
	return nil, err
}
