// Package permissions binds explicit user consent to live, server-created runs.
// It is an application authorization boundary, not an OS sandbox.
package permissions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/fileidentity"
)

var ErrDenied = errors.New("permission denied")
var ErrInactive = errors.New("run is no longer active")

var capabilities = map[string]bool{
	"file_read": true, "file_write": true, "shell": true, "network": true,
	"sudo":         true,
	"browser_read": true, "browser_observe": true, "browser_control": true, "computer_observe": true,
	"computer_control": true, "plugin_execute": true, "mcp_execute": true,
}

func ValidCapability(s string) bool { return capabilities[s] }

// Run identity is supplied by Go, never by the model or a plugin.
type Run struct {
	// Different endpoints of one ACP Run may have different AutoApprove policies.
	registration     *byte
	sideChat         *sideChatAccess
	BindingRevision  int64               `json:"-"`
	RunID            string              `json:"run_id"`
	TaskID           string              `json:"task_id"`
	TaskTitle        string              `json:"-"` // display context for concurrent file-conflict diagnostics
	ProjectID        string              `json:"project_id"`
	EmployeeID       string              `json:"employee_id"`
	Root             string              `json:"-"`
	SSH              SSHWorkspace        `json:"-"`
	Context          context.Context     `json:"-"`
	MCPServers       []string            `json:"-"` // immutable Go-owned server allowlist, never model input
	MCPAllowedTools  map[string][]string `json:"-"` // restricted servers only; also excludes their shared resource access
	ToolCapabilities []string            `json:"-"` // frozen role-native tool groups; nil is legacy all
	OwnedPaths       []string            `json:"-"` // optional declared relative write scopes from delegate_tasks
	ReviewOnly       bool                `json:"-"` // engine-generated review, not ordinary read_only work
	ReadOnly         bool                `json:"-"` // task-level read-only downgrade: forbids writes, shell, plugins/MCP, memory/skill saves
	AutoApprove      bool                `json:"-"` // Loop and Persist work: every permission the role allows is granted without asking
	WorkspaceMissing string              `json:"-"` // deleted/moved project folder: every workspace tool is refused
}

// FileOwnership describes another live run currently owning or declaring a write scope over a file.
type FileOwnership struct {
	RunID      string
	TaskID     string
	TaskTitle  string
	EmployeeID string
	Declared   bool
}
type Request struct {
	ID              string    `json:"id"`
	RunID           string    `json:"run_id"`
	TaskID          string    `json:"task_id"`
	ProjectID       string    `json:"project_id"`
	EmployeeID      string    `json:"employee_id"`
	Capability      string    `json:"capability"`
	RunAllowed      bool      `json:"run_allowed,omitempty"`
	AllowedScopes   [1]string `json:"allowed_scopes,omitzero"`
	CallID          string    `json:"tool_call_id,omitempty"`
	Operation       string    `json:"operation,omitempty"`
	BindingRevision int64     `json:"binding_revision"`
	Resource        string    `json:"resource"`
	Reason          string    `json:"reason"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	ExpiresAt       time.Time `json:"expires_at"`
}
type entry struct {
	request  Request
	ctx      context.Context
	decision chan struct{}
}
type lease struct {
	runID string
	gate  chan struct{}
	file  *claim
}

type fileKey struct{ authority, path string }

// claim records which live run is changing a file while teammates run in parallel.
type claim struct {
	runID, taskID, employeeID string
	key                       fileKey
	resource                  string // original spelling for the UI; never includes the authority scope
	gate                      chan struct{}
	pending                   int // includes same-run callers waiting on the gate
	committed                 bool
}

// ErrClaimed means another live run in the same workspace owns the file.
var ErrClaimed = errors.New("file is being changed by a teammate")

type Broker struct {
	mu          sync.Mutex
	runs        map[string]Run
	oneShots    map[onceKey]*onceApproval
	runGrants   map[string]map[string]bool // run ID → explicitly approved capability
	requests    map[string]*entry
	gates       map[string]chan struct{}
	leases      map[string]lease
	claims      map[fileKey]*claim
	ttl         time.Duration
	audit       func(Request)
	policies    map[string]Policy
	policyPath  string
	policyStore ProjectPolicyStore
	defaultMode string
	defaultPath string
}

func New(ttl time.Duration, audit func(Request)) *Broker {
	if ttl <= 0 {
		ttl = 2 * time.Minute
	}
	return &Broker{runs: map[string]Run{}, requests: map[string]*entry{}, gates: map[string]chan struct{}{}, leases: map[string]lease{}, claims: map[fileKey]*claim{}, ttl: ttl, audit: audit, oneShots: make(map[onceKey]*onceApproval)}
}
func randomID() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func (b *Broker) Register(ctx context.Context, run Run) (string, func()) {
	if run.IsSideChat() {
		run.AutoApprove, run.ReviewOnly = false, false
		run.TaskID, run.TaskTitle = "", ""
	}
	if run.ReviewOnly || run.IsSideChat() {
		run.ReadOnly = true
		run.MCPServers = nil
		run.MCPAllowedTools = nil
		run.OwnedPaths = nil
	}
	run.MCPServers = append([]string(nil), run.MCPServers...)
	if run.MCPAllowedTools != nil {
		frozen := make(map[string][]string, len(run.MCPAllowedTools))
		for id, names := range run.MCPAllowedTools {
			frozen[id] = slices.Clone(names)
		}
		run.MCPAllowedTools = frozen
	}
	run.ToolCapabilities = slices.Clone(run.ToolCapabilities)
	run.OwnedPaths = normalizeOwnedScopes(run.OwnedPaths)
	token := randomID()
	run.registration = new(byte)
	run.Context = ctx
	if _, ok := ctx.Value(repoMapKey{}).(repoMapGrant); ok && !run.AllowsTool("repo_map") {
		run.Context = context.WithValue(ctx, repoMapKey{}, repoMapGrant{})
	}
	b.mu.Lock()
	if b.policyStore != nil && run.ProjectID != "" {
		p, err := b.policyRecordLocked(run.ProjectID)
		if err != nil {
			run.BindingRevision = -1
		} else {
			run.BindingRevision = p.BindingRevision
		}
	}
	b.runs[token] = run
	b.mu.Unlock()
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.runs, token)
			delete(b.runGrants, run.RunID)
			for key := range b.oneShots {
				if key.runID == run.RunID {
					delete(b.oneShots, key)
				}
			}

			for _, e := range b.requests {
				if e.request.RunID == run.RunID && e.request.Status == "pending" {
					e.finishLocked("cancelled")
				}
			}
			for id, l := range b.leases {
				if l.runID == run.RunID {
					<-l.gate
					delete(b.leases, id)
				}
			}
			for path, c := range b.claims {
				if c.runID == run.RunID {
					delete(b.claims, path)
				}
			}
			b.mu.Unlock()
		})
	}
	stop := context.AfterFunc(ctx, cleanup)
	return token, func() { stop(); cleanup() }
}
func (b *Broker) Lookup(token string) (Run, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	run, ok := b.runs[token]
	if !ok || (run.Context != nil && run.Context.Err() != nil) || !b.bindingCurrentLocked(run) {
		return Run{}, ErrInactive
	}
	run.ToolCapabilities = slices.Clone(run.ToolCapabilities)
	run.OwnedPaths = normalizeOwnedScopes(run.OwnedPaths)
	return run, nil
}
func (b *Broker) activeLocked(run Run) bool {
	_, ok := b.activeRunLocked(run)
	return ok && !run.IsSideChat()
}

func (b *Broker) activeRunLocked(run Run) (Run, bool) {
	for _, r := range b.runs {
		if r.sideChat == run.sideChat && (run.registration == nil || r.registration == run.registration) && r.RunID == run.RunID && r.ProjectID == run.ProjectID && r.Root == run.Root && (r.Context == nil || r.Context.Err() == nil) && b.bindingCurrentLocked(r) {
			return r, true
		}
	}
	return Run{}, false
}

// Begin serializes side-effecting plugin calls across all runs of the same project.
// The lease lasts until the matching tool_result (or run cancellation), not approval alone.
func (b *Broker) Begin(ctx context.Context, run Run, callID string) error {
	return b.begin(ctx, run, callID, nil)
}

// BeginFile claims an absolute file path for this run and serializes writes to that
// path only, so parallel teammates can edit different files at the same time. A file
// already claimed by another live run is rejected instead of silently overwritten.
// Claims last for the whole run because a member's later edits build on its earlier ones.
func (b *Broker) BeginFile(ctx context.Context, run Run, callID, path string) error {
	return b.beginFile(ctx, run, callID, fileKey{path: fileidentity.Local(path)}, path)
}

// BeginSSHFile scopes the absolute remote path by verified authority, not project
// or root: nested checkouts on the same host can still address the same file.
func (b *Broker) BeginSSHFile(ctx context.Context, run Run, callID, authority, path string) error {
	if authority == "" {
		return errors.New("SSH authority required")
	}
	return b.beginFile(ctx, run, callID, sshKey(authority, path), path)
}

func (b *Broker) claimLocked(key fileKey) *claim {
	c := b.claims[key]
	if c == nil && key.authority == "" {
		for held, other := range b.claims {
			if held.authority == "" && fileidentity.Equal(held.path, key.path) {
				c = other
				break
			}
		}
	}
	return c
}

func (b *Broker) reserveLocked(run Run, key fileKey, resource string) (*claim, error) {
	if (key.authority != "") != IsRemoteRootKey(run.Root) {
		return nil, ErrDenied
	}
	if key.authority != "" && !validRemoteAbsolute(key.path) {
		return nil, ErrDenied
	}
	if key.authority != "" && run.SSH != (SSHWorkspace{}) {
		if !run.validSSH() || key.authority != run.SSH.AuthorityID || run.SSH.relative(resource) == "" {
			return nil, ErrDenied
		}
	}
	c := b.claimLocked(key)
	if c != nil && c.runID != run.RunID {
		if b.liveRunLocked(c.runID) {
			title := b.runTitleLocked(c.runID)
			return nil, fmt.Errorf("%w: %s is owned by member %s (task %s%s) running in parallel; do not edit it or work around this with shell. Continue with your own files and report the needed change", ErrClaimed, resource, c.employeeID, c.taskID, formatTaskTitleSuffix(title))
		}
		c = nil
	}
	if owner, ok := b.scopeOwnerLocked(run, resource); ok {
		return nil, fmt.Errorf("%w: %s is within the declared write scope of member %s (task %s%s) running in parallel; do not edit it or work around this with shell. Continue with your own files and report the needed change", ErrClaimed, resource, owner.EmployeeID, owner.TaskID, formatTaskTitleSuffix(owner.TaskTitle))
	}
	if c == nil {
		c = &claim{runID: run.RunID, taskID: run.TaskID, employeeID: run.EmployeeID, key: key, resource: resource, gate: make(chan struct{}, 1)}
		b.claims[key] = c
	}
	c.pending++
	return c, nil
}

func (b *Broker) beginFile(ctx context.Context, run Run, callID string, key fileKey, resource string) error {
	b.mu.Lock()
	live, ok := b.activeRunLocked(run)
	if !ok || live.IsSideChat() {
		b.mu.Unlock()
		return ErrInactive
	}
	c, err := b.reserveLocked(live, key, resource)
	b.mu.Unlock()
	if err != nil {
		return err
	}
	err = b.begin(ctx, live, callID, c)
	if err != nil {
		b.mu.Lock()
		b.finishClaim(c, false)
		b.mu.Unlock()
	}
	return err
}

// Called under b.mu: an aborted call cannot drop a sibling's pending ownership.
func (b *Broker) finishClaim(c *claim, success bool) {
	if c == nil {
		return
	}
	c.pending--
	c.committed = c.committed || success
	if c.pending == 0 && !c.committed && b.claims[c.key] == c {
		delete(b.claims, c.key)
	}
}

// Abort releases a call that was denied before execution and drops any file claim
// that this call alone created, so a refused write does not lock out teammates.
func (b *Broker) Abort(run Run, callID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := run.RunID + ":" + callID
	if l, ok := b.leases[key]; ok {
		<-l.gate
		delete(b.leases, key)
		b.finishClaim(l.file, false)
	}
}

// Claims lists current file ownership in a project for the UI and tests.
func (b *Broker) Claims(projectID string) map[string]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]string{}
	for _, c := range b.claims {
		for _, r := range b.runs {
			if r.RunID == c.runID && r.ProjectID == projectID {
				out[c.resource] = c.taskID
			}
		}
	}
	return out
}
func (b *Broker) liveRunLocked(runID string) bool {
	for _, r := range b.runs {
		if r.RunID == runID && (r.Context == nil || r.Context.Err() == nil) {
			return true
		}
	}
	return false
}

func (b *Broker) runTitleLocked(runID string) string {
	for _, r := range b.runs {
		if r.RunID == runID {
			return r.TaskTitle
		}
	}
	return ""
}

func formatTaskTitleSuffix(title string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	if len(title) > 80 {
		title = title[:80] + "…"
	}
	return fmt.Sprintf(": %q", title)
}

func normalizeOwnedScopes(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		if p == "" {
			continue
		}
		p = filepath.ToSlash(filepath.Clean(p))
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimSuffix(p, "/")
		if p == "" || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") {
			continue
		}
		out = append(out, p)
	}
	return out
}

func pathMatchesOwnedScopes(root, resource string, owned []string) bool {
	if root == "" || resource == "" || len(owned) == 0 {
		return false
	}
	rel, err := filepath.Rel(root, resource)
	if err != nil {
		// Retry using normalized local identities for case/symlink variants.
		rel, err = filepath.Rel(fileidentity.Local(root), fileidentity.Local(resource))
		if err != nil {
			return false
		}
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return false
	}
	return matchesScope(rel, owned)
}

func matchesScope(rel string, owned []string) bool {
	lowRel := strings.ToLower(rel)
	for _, scope := range owned {
		lowScope := strings.ToLower(scope)
		if lowScope == "." || lowRel == lowScope || strings.HasPrefix(lowRel, lowScope+"/") {
			return true
		}
	}
	return false
}

func (b *Broker) scopeOwnerLocked(run Run, resource string) (FileOwnership, bool) {
	for _, other := range b.runs {
		if other.RunID == run.RunID || other.ReadOnly || len(other.OwnedPaths) == 0 {
			continue
		}
		if other.Context != nil && other.Context.Err() != nil {
			continue
		}
		if run.ProjectID != "" && other.ProjectID != "" && other.ProjectID != run.ProjectID {
			continue
		}
		if matchesDeclaration(run, other, resource) {
			return FileOwnership{
				RunID:      other.RunID,
				TaskID:     other.TaskID,
				TaskTitle:  other.TaskTitle,
				EmployeeID: other.EmployeeID,
				Declared:   true,
			}, true
		}
	}
	return FileOwnership{}, false
}

// FileOwner reports whether another live run currently holds a write claim or
// declared write scope covering this local file path. Non-blocking, for read
// concurrency warnings and diagnostics.
func (b *Broker) FileOwner(run Run, resource string) (FileOwnership, bool) {
	key := fileKey{path: fileidentity.Local(resource)}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.claimLocked(key)
	if c != nil && c.runID != run.RunID && b.liveRunLocked(c.runID) {
		return FileOwnership{
			RunID:      c.runID,
			TaskID:     c.taskID,
			TaskTitle:  b.runTitleLocked(c.runID),
			EmployeeID: c.employeeID,
			Declared:   false,
		}, true
	}
	return b.scopeOwnerLocked(run, resource)
}
func (b *Broker) begin(ctx context.Context, run Run, callID string, file *claim) error {
	if callID == "" || len(callID) > 256 {
		return errors.New("tool call ID required")
	}
	key := run.RunID + ":" + callID
	b.mu.Lock()
	if !b.activeLocked(run) {
		b.mu.Unlock()
		return ErrInactive
	}
	if _, exists := b.leases[key]; exists {
		b.mu.Unlock()
		return errors.New("duplicate tool call")
	}
	var gate chan struct{}
	if file != nil {
		gate = file.gate
	} else {
		gate = b.gates[run.ProjectID]
		if gate == nil {
			gate = make(chan struct{}, 1)
			b.gates[run.ProjectID] = gate
		}
	}
	b.mu.Unlock()
	var runDone <-chan struct{}
	if run.Context != nil {
		runDone = run.Context.Done()
	}
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-runDone:
		return ErrInactive
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.activeLocked(run) {
		<-gate
		return ErrInactive
	}
	if _, exists := b.leases[key]; exists {
		<-gate
		return errors.New("duplicate tool call")
	}
	b.leases[key] = lease{runID: run.RunID, gate: gate, file: file}
	return nil
}

// ReleaseFailed ends a call whose tool reported an error. A file claim created by
// that failed call is dropped, so a failed edit never locks teammates out.
func (b *Broker) ReleaseFailed(run Run, callID string) { b.Abort(run, callID) }

func (b *Broker) Release(run Run, callID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := run.RunID + ":" + callID
	if l, ok := b.leases[key]; ok {
		<-l.gate
		delete(b.leases, key)
		b.finishClaim(l.file, true)
	}
}
func (b *Broker) Ask(ctx context.Context, run Run, capability, resource, reason string) error {
	return b.ask(ctx, run, capability, resource, reason, "", "")
}

func (b *Broker) ask(ctx context.Context, run Run, capability, resource, reason, callID, operation string) error {
	_, err := b.askStatus(ctx, run, capability, resource, reason, callID, operation)
	return err
}

// AskStatus is Ask that also reports how the request was allowed: "allowed" for an
// explicit user decision, "allowed_policy"/"allowed_run" for a standing grant or
// an automatic (Loop/Persist) run.
func (b *Broker) AskStatus(ctx context.Context, run Run, capability, resource, reason string) (string, error) {
	return b.askStatus(ctx, run, capability, resource, reason, "", "")
}

// Only the waiter audits the terminal transition, after the pending audit.
func (e *entry) finishLocked(status string) {
	if e.request.Status != "pending" {
		return
	}
	e.request.Status = status
	e.ctx = nil
	close(e.decision)
}

func (e *entry) availableLocked() bool {
	if e.request.Status != "pending" {
		return false
	}
	if e.ctx.Err() != nil {
		e.finishLocked("cancelled")
		return false
	}
	if !time.Now().Before(e.request.ExpiresAt) {
		e.finishLocked("expired")
		return false
	}
	return true
}

func (r Request) allowsRun() bool {
	return r.AllowedScopes[0] == "" && (r.RunAllowed || r.Capability == "computer_observe" || r.Capability == "computer_control")
}

func fileResourcePolicy(root, resource string) PathPolicy {
	if root != "" && !IsRemoteRootKey(root) {
		if rel, err := filepath.Rel(root, resource); err == nil && filepath.IsLocal(rel) {
			return ClassifyPath(rel)
		}
	}
	// SSH already classified the confined relative path. Its display path may
	// use either host's separators and include protected ancestors above root.
	name := strings.ReplaceAll(resource, `\`, "/")
	if path.IsAbs(name) || (len(name) >= 3 && name[1:3] == ":/") {
		name = path.Base(name)
	}
	return ClassifyPath(name)
}

func (b *Broker) askStatus(ctx context.Context, run Run, capability, resource, reason, callID, operation string) (string, error) {
	if !ValidCapability(capability) {
		return "", fmt.Errorf("unknown capability %q", capability)
	}
	if !run.AllowsPermission(capability) {
		return "", fmt.Errorf("%w: this tool category is disabled for the role", ErrDenied)
	}
	command := capability == "shell" || capability == "sudo"
	publish := command && PublishCommand(resource)
	highRisk := publish || capability == "sudo" || (command && sudoCommand.MatchString(resource))
	if (!command && len(resource) > 8192) || len(reason) > 8192 {
		return "", errors.New("permission description too long")
	}
	credential := false
	if capability == "file_write" || capability == "file_read" {
		credential = fileResourcePolicy(run.Root, resource) != PathNormal
	}
	if command {
		resource = SafeText(resource, 4096)
	} else {
		resource = RedactAuditText(resource)
	}
	if len(resource) > 8192 {
		return "", errors.New("permission description too long")
	}
	now := time.Now().UTC()
	e := &entry{request: Request{ID: randomID(), RunID: run.RunID, TaskID: run.TaskID, ProjectID: run.ProjectID, EmployeeID: run.EmployeeID, Capability: capability, Resource: resource, Reason: RedactAuditText(reason), CallID: callID, Operation: operation, Status: "pending", CreatedAt: now, ExpiresAt: now.Add(b.ttl)}, ctx: ctx, decision: make(chan struct{})}
	b.mu.Lock()
	registered, ok := b.activeRunLocked(run)
	if !ok {
		b.mu.Unlock()
		return "", ErrInactive
	}
	if registered.IsSideChat() || !registered.AllowsPermission(capability) {
		b.mu.Unlock()
		return "", ErrDenied
	}
	if ctx.Err() != nil {
		b.mu.Unlock()
		return "", ctx.Err()
	}
	e.request.BindingRevision = registered.BindingRevision
	requirePrompt := callID != "" || credential
	if registered.AutoApprove { // Go-owned registration only, never the caller's copy
		e.request.Status, e.request.Reason = "allowed_policy", autoApproveReason+e.request.Reason
		granted := e.request
		b.mu.Unlock()
		b.record(granted)
		return granted.Status, nil
	}
	if requirePrompt || highRisk {
		e.request.AllowedScopes = [1]string{"once"}
	} else if capability == "shell" || capability == "file_write" {
		e.request.RunAllowed = true
	}
	useRun := e.request.allowsRun() && b.runGrants[run.RunID][capability]
	if !requirePrompt && (useRun || b.grantedLocked(run, capability)) {
		e.request.Status = "allowed_policy"
		if useRun {
			e.request.Status = "allowed_run"
		}
		granted := e.request
		b.mu.Unlock()
		b.record(granted)
		return granted.Status, nil
	}
	// Keep the in-memory inbox bounded; durable decisions go to the event audit.
	if len(b.requests) >= 512 {
		for id, old := range b.requests {
			if old.request.Status != "pending" {
				delete(b.requests, id)
			}
		}
		if len(b.requests) >= 512 {
			b.mu.Unlock()
			return "", errors.New("too many pending approvals")
		}
	}
	b.requests[e.request.ID] = e
	pending := e.request
	b.mu.Unlock()
	b.record(pending)
	timer := time.NewTimer(time.Until(pending.ExpiresAt))
	defer timer.Stop()
	select {
	case <-e.decision:
	case <-ctx.Done():
	case <-timer.C:
	}
	b.mu.Lock()
	live := b.activeLocked(run) && ctx.Err() == nil
	if !live {
		e.finishLocked("cancelled")
	} else {
		e.finishLocked("expired")
	}
	final := e.request
	b.mu.Unlock()
	b.record(final)
	if final.Status != "allowed" || !live {
		return "", fmt.Errorf("%w: %s (%s)", ErrDenied, capability, final.Status)
	}
	return final.Status, nil
}
func (b *Broker) Resolve(id string, allow bool) error {
	return b.ResolveScope(id, allow, "once")
}
func (b *Broker) List(projectID string) []Request {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Request, 0)
	for _, e := range b.requests {
		if projectID == "" || e.request.ProjectID == projectID {
			out = append(out, e.request)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// PendingRuns returns the run IDs with an unanswered request: the cheap view
// status polling needs, without copying and sorting settled requests.
func (b *Broker) PendingRuns() map[string]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]bool{}
	for _, e := range b.requests {
		if e.request.Status == "pending" {
			out[e.request.RunID] = true
		}
	}
	return out
}

func (b *Broker) record(r Request) {
	if b.audit != nil {
		b.audit(r)
	}
}

// SafeText bounds diagnostic text rather than recording complete file contents.
func SafeText(s string, n int) string {
	s = strings.ReplaceAll(RedactAuditText(s), "\x00", "")
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
