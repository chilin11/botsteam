package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/remotessh"
)

// This private, disposable journal is not the activity DB, model context, or
// a workspace snapshot. Rows are independent successful publication receipts;
// never combine snapshots across intervening tools, people, or external writes.
const patchTTL = 7 * 24 * time.Hour
const patchPage = 32

type patchLine struct {
	Kind   string `json:"kind"`
	Number int    `json:"number"`
	Text   string `json:"text"`
}
type turnPatch struct {
	TaskID     string      `json:"task_id"`
	EmployeeID string      `json:"employee_id"`
	Tool       string      `json:"tool"`
	Source     string      `json:"source,omitempty"`
	Created    bool        `json:"created,omitempty"`
	At         time.Time   `json:"at"`
	Reason     string      `json:"reason,omitempty"`
	Lines      []patchLine `json:"lines,omitempty"`
	bytes      int
}

var credentialLine = regexp.MustCompile(`(?i)(-----BEGIN [^-\n]*PRIVATE KEY|\b(?:sk[-_](?:live[-_]|proj[-_])?|gh[pousr]_|github_pat_|xox[baprs]-|AKIA|ASIA|AIza)[A-Za-z0-9_-]{8,}|\bBearer\s+[A-Za-z0-9._~/+=-]+|://[^/\s:@]+:[^/\s@]+@|(?:password|passwd|secret|token|api[_-]?key|private[_-]?key|authorization|access[_-]?key)[\w-]*["']?\s*[:=]|\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.)`)
var opaqueToken = regexp.MustCompile(`[A-Za-z0-9+/=_-]{40,}`)
var privatePath = regexp.MustCompile(`(?i)(?:^|[/\\. _-])(?:secrets?|credentials?|passwords?|tokens?|id_rsa|id_ed25519|\.npmrc|\.netrc)(?:[/\\. _-]|$)`)

func auditSecret(text string) bool {
	return strings.Contains(permissions.RedactAuditText(text), "[redacted]")
}

func newTurnPatch(tool string, run permissions.Run, name, before, after string, existed bool) turnPatch {
	p := turnPatch{TaskID: run.TaskID, EmployeeID: run.EmployeeID, Tool: tool, Created: !existed, At: time.Now().UTC()}
	if permissions.ClassifyPath(name) != permissions.PathNormal || privatePath.MatchString(name) || credentialLine.MatchString(before) || credentialLine.MatchString(after) || auditSecret(before) || auditSecret(after) {
		p.omit("private")
	}
	return p
}
func (p *turnPatch) omit(reason string) {
	if p.Reason == "" {
		p.Reason = reason
	}
	p.Lines = nil
}
func (p *turnPatch) collectAll(kind string, lines []string) {
	for i, s := range lines {
		if p.Reason != "" {
			return
		}
		p.collect(kind, i+1, s)
	}
}
func (p *turnPatch) collect(kind string, n int, line string) {
	if p.Reason != "" {
		return
	}
	if len(p.Lines) >= 64 || p.bytes+len(line) > 4096 {
		p.omit("limit")
		return
	}
	if opaqueToken.MatchString(line) || strings.IndexFunc(line, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
		p.omit("private")
		return
	}
	p.bytes += len(line)
	p.Lines = append(p.Lines, patchLine{kind, n, line})
}

// Store only a hash of the lookup tuple; never accept a client-supplied receipt
// ID or filesystem path. An old receipt is inaccessible after task deletion.
func patchKey(project, task, name string) string {
	return fileVersion([]byte(project + "\x00" + task + "\x00" + name))
}

func (s *Server) patchJournal(create bool) (*sql.DB, error) {
	if s.services.DataDir == "" {
		return nil, fs.ErrNotExist
	}
	dir := filepath.Join(s.services.DataDir, "turn-patches")
	name := filepath.Join(dir, "receipts.db")
	if !create {
		if _, err := os.Lstat(dir); err != nil {
			return nil, err
		}
	}
	if err := remotessh.EnsurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	st, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && create {
		f, e := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if e != nil {
			return nil, e
		}
		if e = f.Close(); e != nil {
			return nil, e
		}
	} else if err != nil {
		return nil, err
	} else if !st.Mode().IsRegular() {
		return nil, errors.New("unsafe patch journal")
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/"), RawQuery: "_secure_delete=on&_busy_timeout=1000"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if create {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS receipts(seq INTEGER PRIMARY KEY, lookup TEXT NOT NULL, at INTEGER NOT NULL, receipt BLOB NOT NULL); CREATE INDEX IF NOT EXISTS ix_patch_lookup ON receipts(lookup,seq);`)
	}
	if err == nil {
		_, err = db.Exec(`DELETE FROM receipts WHERE at<=?`, time.Now().Add(-patchTTL).Unix())
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// PrepareLocalACPRun binds private tools and an observation-only diff callback.
func (s *Server) PrepareLocalACPRun(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID string) (engine.RunSetup, error) {
	if task != nil && task.Kind == core.TaskKindReview {
		return engine.RunSetup{}, engine.ErrLocalACPReviewUnsupported
	}
	setup, err := s.prepareACPTeamTools(ctx, task, project, emp, runID, nil)
	if err != nil || s == nil || task == nil || project == nil || !emp.IsACPEmployee() || runID == "" || task.ProjectID != project.ID || task.AssignedEmployeeID != emp.ID || project.Workspace.IsRemote() || core.IsDirectorylessProject(project) || engine.MissingWorkspace(ctx) != "" || !filepath.IsAbs(project.RootPath) {
		setup.ACPBrowserDisabled = true
		return setup, err
	}
	root, err := filepath.EvalSymlinks(project.RootPath)
	if err == nil && !task.ReadOnly && s.services.MCP != nil {
		// The project's MCP servers go to agy as configured, like a Pi Run's
		// snapshot; BotsTeam does not ask or filter (agy owns tool permission).
		snapshot, _, mcpErr := s.services.MCP.Snapshot(project.ID, root, "", 0)
		if mcpErr != nil {
			if setup.Cleanup != nil {
				setup.Cleanup()
			}
			return engine.RunSetup{}, mcpErr
		}
		setup.MCPSnapshot = snapshot
	}
	// Classify the directory components, not the drive letter or UNC volume.
	rootComponents := strings.Trim(filepath.ToSlash(strings.TrimPrefix(root, filepath.VolumeName(root))), "/")
	if err != nil || rootComponents != "" && blockedPath(rootComponents) {
		setup.ACPBrowserDisabled = true
		return setup, nil // optional receipt; do not change ACP admission
	}
	socket, closeShell, err := s.prepareACPHostShell(ctx, task, project, emp, runID, root)
	if err != nil {
		if setup.Cleanup != nil {
			setup.Cleanup()
		}
		return engine.RunSetup{}, err
	}
	if socket != "" {
		previous := setup.Cleanup
		setup.ACPHostShellSocket = socket
		setup.Cleanup = func() {
			closeShell()
			if previous != nil {
				previous()
			}
		}
	}
	// A missing/offline panel can use headless. An endpoint failure after
	// selecting the panel must not switch to another browser.
	if socket, closeBrowser, browserErr := s.prepareACPBrowser(ctx, task, project, emp, runID, root); browserErr != nil {
		setup.ACPBrowserDisabled = true
	} else if socket != "" {
		previous := setup.Cleanup
		setup.ACPBrowserSocket = socket
		setup.Cleanup = func() {
			closeBrowser()
			if previous != nil {
				previous()
			}
		}
	}
	run := permissions.Run{TaskID: task.ID, EmployeeID: emp.ID, ProjectID: project.ID, RunID: runID, Root: root}
	declaredRoot := filepath.Clean(project.RootPath)
	setup.ACPFileDiff = func(raw, before, after string, existed bool) string {
		// The strings come from ACP, not a read of the current file. Reject
		// a path outside the actual root, a symlink alias, or protected data.
		name := raw
		if filepath.IsAbs(name) {
			if filepath.ToSlash(filepath.Clean(name)) != filepath.ToSlash(name) {
				return ""
			}
			rel, _ := filepath.Rel(root, name)
			if !filepath.IsLocal(rel) {
				rel, _ = filepath.Rel(declaredRoot, name) // macOS /var vs /private/var, etc.
			}
			name = rel
		}
		name = filepath.ToSlash(name)
		if actual, err := filepath.EvalSymlinks(declaredRoot); err != nil || actual != root {
			return ""
		}
		if !validTurnPatchPath(name) || s.allowedFile(root, name) != nil || len(before)+len(after) > 2*maxFileBytes || !utf8.ValidString(before) || !utf8.ValidString(after) || strings.IndexByte(before, 0) >= 0 || strings.IndexByte(after, 0) >= 0 || before == after && existed {
			return ""
		}
		tool := "edit"
		if !existed {
			tool = "write"
		}
		p := newTurnPatch(tool, run, name, before, after, existed)
		p.Source = "acp" // provider-reported, not an independently verified publication
		observeFileLines(before, after, &p)
		s.saveTurnPatch(run, name, p)
		return name
	}
	return setup, nil
}

func validTurnPatchPath(name string) bool {
	return len(name) <= 512 && fs.ValidPath(name) && name != "." && filepath.IsLocal(name) && !strings.ContainsAny(name, "\\:\x00\r\n") && !blockedPath(name)
}

// observeWrite returns the model-facing line counts for a published write and
// keeps a private receipt only when `before` is exactly the replaced content
// (exact=false: e.g. an SSH CAS against a version other than the one read).
// Local and SSH (Pi or ACP) file tools share this; shell writes never reach it.
func (s *Server) observeWrite(run permissions.Run, tool, name, before, after string, existed, exact bool) *lineChanges {
	if !exact {
		return observedLineChanges(before, after)
	}
	patch := newTurnPatch(tool, run, name, before, after, existed)
	changes := observeFileLines(before, after, &patch)
	s.saveTurnPatch(run, name, patch)
	return changes
}

func (s *Server) saveTurnPatch(run permissions.Run, name string, p turnPatch) {
	if len(name) > 512 || len(run.TaskID) > 256 || len(run.EmployeeID) > 256 {
		return
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return
	}
	if len(raw) > 12<<10 {
		p.omit("limit")
		raw, _ = json.Marshal(p)
	}
	s.turnPatchMu.Lock()
	defer s.turnPatchMu.Unlock()
	db, err := s.patchJournal(true)
	if err != nil {
		return
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO receipts(lookup,at,receipt) VALUES(?,?,?)`, patchKey(run.ProjectID, run.TaskID, name), p.At.Unix(), raw); err != nil {
		return
	}
	if _, err = tx.Exec(`DELETE FROM receipts WHERE seq <= (SELECT seq FROM receipts ORDER BY seq DESC LIMIT 1 OFFSET 512)`); err != nil {
		return
	}
	_ = tx.Commit()
}

func (s *Server) readTurnPatches(keys []any) ([]turnPatch, bool, error) {
	out := []turnPatch{}
	s.turnPatchMu.Lock()
	defer s.turnPatchMu.Unlock()
	db, err := s.patchJournal(false)
	if errors.Is(err, fs.ErrNotExist) {
		return out, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer db.Close()
	// keys are derived from the authorized task + its actual direct children.
	rows, err := db.Query(`SELECT receipt FROM (SELECT seq,receipt FROM receipts WHERE lookup IN (`+strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")+`) ORDER BY seq DESC LIMIT 33) ORDER BY seq`, keys...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var p turnPatch
		if err = rows.Scan(&raw); err != nil {
			return nil, false, err
		}
		if len(raw) > 12<<10 || json.Unmarshal(raw, &p) != nil {
			return nil, false, errors.New("invalid receipt")
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > patchPage {
		return out[1:], true, nil
	}
	return out, false, nil
}
func (s *Server) handleTurnPatch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	project, name, id := q.Get("project_id"), q.Get("path"), r.PathValue("id")
	if project == "" || !validTurnPatchPath(name) {
		writeError(w, 400, "valid project and relative file required")
		return
	}
	ids, err := s.store.TurnPatchScope(r.Context(), project, id)
	if err != nil {
		writeError(w, 500, "cannot read task")
		return
	}
	if len(ids) == 0 {
		writeError(w, 404, "task not found in project")
		return
	}
	keys := make([]any, 0, len(ids))
	for _, taskID := range ids {
		keys = append(keys, patchKey(project, taskID, name))
	}
	patches, more, err := s.readTurnPatches(keys)
	if err != nil {
		writeError(w, 503, "historical receipts unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"project_id": project, "task_id": id, "path": name, "operations": patches, "omitted_earlier": more})
}
