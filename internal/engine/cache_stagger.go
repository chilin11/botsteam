package engine

import (
	"context"
	"sync"
	"time"

	"botsteam/internal/core"
)

// defaultPrefixStaggerCap bounds how long sibling shards wait for the first
// cold-start run to begin streaming and populate the provider prompt cache.
const defaultPrefixStaggerCap = 8 * time.Second

func runToolMode(t *core.Task, remote bool) string {
	switch {
	case t != nil && t.Kind == core.TaskKindReview && remote:
		return "ssh-review"
	case t != nil && t.Kind == core.TaskKindReview:
		return "review"
	case t != nil && t.ReadOnly && remote:
		return "ssh-ro"
	case t != nil && t.ReadOnly:
		return "ro"
	case remote:
		return "ssh"
	default:
		return ""
	}
}

// runCacheKey extends promptCacheKey with toolset mode (read_only / SSH) so
// runs with different tool catalogs do not collide on one provider cache key.
// Ordinary local read-write runs keep the exact promptCacheKey value.
func runCacheKey(emp *core.Employee, system string, t *core.Task, remote bool) string {
	if emp == nil {
		return ""
	}
	mode := runToolMode(t, remote)
	if mode == "" {
		return promptCacheKey(emp, system)
	}
	return "bt-" + shortHash(emp.ID, emp.ProviderID, emp.ModelID, system, mode)
}

// Legacy delegated tasks have no conversation ID. Their siblings may share a
// prefix, but unrelated roots in the project must not share mutable history.
func memberConversationScope(t *core.Task) string {
	if t.ConversationID == "" {
		return "legacy-parent:" + t.ParentID
	}
	return t.ConversationID
}

// sessionAffinity selects the x-session-affinity routing header. Root chats
// keep their persisted conversation session ID. Delegated members share one
// prefix affinity per project, conversation, Bot, model, system and tool mode
// even when concurrent or read-only runs isolate their mutable JSONL history,
// so gateways route sibling shards to the same warm cache backend.
func sessionAffinity(t *core.Task, emp *core.Employee, system string, plan sessionPlan, remote bool, runID string) string {
	if t != nil && t.ParentID != "" && emp != nil {
		mode := runToolMode(t, remote)
		if mode == "" && t.Kind == "" {
			return "bt-w-" + shortHash(t.ProjectID, memberConversationScope(t), emp.ID, emp.ProviderID, emp.ModelID, system)
		}
		return "bt-w-" + shortHash(t.ProjectID, memberConversationScope(t), emp.ID, emp.ProviderID, emp.ModelID, system, t.Kind, mode)
	}
	if plan.dir != "" {
		return plan.id
	}
	return runID
}

// applyRunCacheEnv populates cache-routing and task-mode environment variables
// for one Pi run. Keeping this out of lifecycle.go preserves file-size bounds.
func applyRunCacheEnv(env map[string]string, t *core.Task, emp *core.Employee, system string, plan sessionPlan, remote bool, runID string) {
	env["BOTSTEAM_CACHE_KEY"] = runCacheKey(emp, system, t, remote)
	env["BOTSTEAM_SESSION_AFFINITY"] = sessionAffinity(t, emp, system, plan, remote, runID)
	if t != nil && t.Kind == core.TaskKindReview {
		env["BOTSTEAM_REVIEW_ONLY"] = "1"
	}
	if t != nil && (t.ReadOnly || t.Kind == core.TaskKindReview) {
		env["BOTSTEAM_READ_ONLY"] = "1"
	}
}

const (
	prefixEvidenceLimit = 256
	prefixEvidenceTTL   = 5 * time.Minute
)

type prefixFlight struct {
	ready       chan struct{}
	streamed    bool
	fingerprint string
}

type prefixRun struct {
	key                        string
	flight                     *prefixFlight
	leader, eligible, observed bool
}

type prefixEvidence struct {
	at          time.Time
	fingerprint string
	cold        int // zero denotes a confirmed warm sample
}

func (e prefixEvidence) waitCap(now time.Time, window, limit time.Duration) time.Duration {
	age := now.Sub(e.at)
	switch {
	case e.at.IsZero(), age < 0:
		return limit
	case e.cold == 0 && age < window:
		return 0
	case age >= prefixEvidenceTTL:
		return limit
	case e.cold >= 3:
		return 0
	case e.cold == 2:
		return min(limit, 2*time.Second)
	default:
		return limit
	}
}

// Flights and runs live only until release. Evidence contains no request data.
type prefixStagger struct {
	mu       sync.Mutex
	cap      time.Duration
	now      func() time.Time
	evidence map[string]prefixEvidence
	inFlight map[string]*prefixFlight
	runs     map[string]*prefixRun
}

func newPrefixStagger() *prefixStagger {
	return &prefixStagger{
		cap:      defaultPrefixStaggerCap,
		now:      time.Now,
		evidence: map[string]prefixEvidence{},
		inFlight: map[string]*prefixFlight{},
		runs:     map[string]*prefixRun{},
	}
}

func prefixStaggerKey(t *core.Task, emp *core.Employee, system, rulesSHA string, remote bool) string {
	if t == nil || t.ParentID == "" || t.ProjectID == "" || system == "" || rulesSHA == "" || emp == nil || emp.ID == "" || emp.IsACPEmployee() {
		return ""
	}
	return t.ParentID + "\x00" + t.ProjectID + "\x00" + memberConversationScope(t) + "\x00" + rulesSHA + "\x00" + runCacheKey(emp, system, t, remote)
}

func (p *prefixStagger) enter(ctx context.Context, runID, key string, window time.Duration, clock ...*phaseClock) (staggered bool, release func(), err error) {
	noop := func() {}
	if p == nil || runID == "" || key == "" || window <= 0 {
		return false, noop, nil
	}
	if err := ctx.Err(); err != nil {
		return false, noop, err
	}
	p.mu.Lock()
	r := &prefixRun{key: key, flight: p.inFlight[key]}
	p.runs[runID] = r
	release = func() { p.forgetRun(runID) }
	now := p.now()
	evidence := p.evidence[key]
	waitCap := evidence.waitCap(now, window, p.cap)
	if waitCap == 0 {
		r.eligible = evidence.cold == 0
		p.mu.Unlock()
		return false, release, nil
	}
	if r.flight == nil {
		r.leader = true
		r.flight = &prefixFlight{ready: make(chan struct{})}
		p.inFlight[key] = r.flight
		p.mu.Unlock()
		return false, release, nil
	}
	p.mu.Unlock()
	if len(clock) > 0 {
		clock[0].begin("warm", "")
		defer clock[0].end()
	}
	timer := time.NewTimer(waitCap)
	defer timer.Stop()
	select {
	case <-r.flight.ready:
		// A failed leader also closes ready. Only a streamed prefix could benefit us.
		p.mu.Lock()
		r.eligible = r.flight.streamed
		p.mu.Unlock()
	case <-timer.C:
	case <-ctx.Done():
		release()
		return false, noop, ctx.Err()
	}
	return true, release, nil
}

func (p *prefixStagger) finishLocked(r *prefixRun, streamed bool) {
	if r.leader && p.inFlight[r.key] == r.flight {
		delete(p.inFlight, r.key)
		r.flight.streamed = streamed
		close(r.flight.ready)
	}
}

// First stream releases siblings but is not evidence of a cache hit.
func (p *prefixStagger) observeRun(runID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if r := p.runs[runID]; r != nil {
		p.finishLocked(r, true)
	}
}

func (p *prefixStagger) observeFirst(runID string, o cacheObservation) {
	if p == nil || o.Call != 1 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.runs[runID]
	if r == nil || r.observed {
		return
	}
	r.observed = true
	fingerprint := o.System + "\x00" + o.Tools
	if r.leader {
		r.flight.fingerprint = fingerprint
		p.finishLocked(r, o.Settled)
	}
	e, exists := p.evidence[r.key]
	// Wire fingerprints only arrive at message end. Discard stale evidence on
	// catalog changes instead of extending a streak across different tools.
	if exists && e.fingerprint != fingerprint {
		delete(p.evidence, r.key)
		e, exists = prefixEvidence{}, false
	}
	warm, known := o.sample()
	if !known {
		return
	}
	now := p.now()
	if warm {
		e.cold = 0
	} else {
		if !r.eligible || (r.flight != nil && r.flight.fingerprint != "" && r.flight.fingerprint != fingerprint) {
			return
		}
		if now.Before(e.at) || now.Sub(e.at) >= prefixEvidenceTTL {
			e.cold = 0
		}
		e.cold = min(3, e.cold+1)
	}
	if !exists && len(p.evidence) >= prefixEvidenceLimit {
		var oldest string
		for key, v := range p.evidence {
			if oldest == "" || v.at.Before(p.evidence[oldest].at) || (v.at.Equal(p.evidence[oldest].at) && key < oldest) {
				oldest = key
			}
		}
		delete(p.evidence, oldest)
	}
	e.at, e.fingerprint = now, fingerprint
	p.evidence[r.key] = e
}

func (p *prefixStagger) forgetRun(runID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r := p.runs[runID]; r != nil {
		delete(p.runs, runID)
		p.finishLocked(r, false)
	}
}

func (e *Engine) waitPrefixWarm(ctx context.Context, t *core.Task, emp *core.Employee, system, rulesSHA string, remote bool, runID string, clock ...*phaseClock) (func(), error) {
	if e == nil || e.prefixStagger == nil {
		return func() {}, nil
	}
	key := prefixStaggerKey(t, emp, system, rulesSHA, remote)
	if key == "" || e.scheduler().interactiveQueued() {
		return func() {}, nil
	}
	window := e.cacheWindows.window(cacheModelKey(emp), time.Now())
	_, release, err := e.prefixStagger.enter(ctx, runID, key, window, clock...)
	return release, err
}
