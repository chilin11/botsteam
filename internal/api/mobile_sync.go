package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

type mobileSync struct {
	mobileOpen
	ThroughEventID int64                      `json:"through_event_id"`
	Window         store.ConversationTaskPage `json:"window"`
	PinnedTurns    []mobilePin                `json:"pinned_turns"`
	Turns          []mobileTurn               `json:"turns"`
	Runtime        mobileOverlay              `json:"runtime_overlay"`
	Reset          bool                       `json:"reset"`
}
type mobilePin struct {
	store.MobileRoot
	Tasks []core.Task `json:"tasks"`
}
type mobileTurn struct {
	RootID         string            `json:"root_id"`
	ThroughEventID int64             `json:"through_event_id"`
	Complete       bool              `json:"complete"`
	Events         []mobileEvent     `json:"events"`
	Gaps           []store.MobileGap `json:"gaps"`
}
type mobileOverlay struct {
	Epoch      string            `json:"epoch"`
	Revision   uint64            `json:"revision"`
	ObservedAt time.Time         `json:"observed_at"`
	Tasks      []mobileTaskState `json:"tasks"`
	Dirty      bool              `json:"dirty"`
}
type mobileTaskState struct {
	TaskID    string `json:"task_id"`
	RunID     string `json:"run_id"`
	Phase     string `json:"phase"`
	PlanState string `json:"plan_state"`
}

var mobileRuntimeEpoch = core.NewID("runtime")
var mobileRevision atomic.Uint64

type mobileSample struct {
	pending  map[string][]string
	refs     map[string]string
	active   int
	revision uint64
	at       time.Time
}

func (s *Server) sampleMobile(project string) (mobileSample, error) {
	sample := mobileSample{pending: map[string][]string{}, refs: map[string]string{}, revision: mobileRevision.Add(1), at: time.Now().UTC()}
	add := func(kind, id, task string) {
		if task != "" {
			sample.pending[task] = append(sample.pending[task], kind)
			sample.refs[kind+":"+id] = task
		}
	}
	if s.engine != nil {
		sample.active = s.engine.ActiveCount()
		questions, err := s.engine.PendingQuestionReferences()
		if err != nil {
			return sample, err
		}
		for _, q := range questions {
			add("question", q.ID, q.TaskID)
		}
	}
	if s.services.Permissions != nil {
		for _, p := range s.services.Permissions.List(project) {
			if p.Status == "pending" && (p.ExpiresAt.IsZero() || sample.at.Before(p.ExpiresAt)) {
				add("approval", p.ID, p.TaskID)
			}
		}
	}
	if remote := s.services.Remote; remote != nil && remote.opts.Credentials != nil {
		for _, p := range remote.opts.Credentials.Pending() {
			add("credential", p.ID, p.TaskID)
		}
	}
	return sample, nil
}

func (s *Server) handleMobileSync(w http.ResponseWriter, r *http.Request) {
	m, q, ok := mobileQuery(w, r, "tail_roots", "before_root_id", "after_root_id", "around_task_id", "refresh_root_id")
	if !ok {
		return
	}
	if !q.Has("tail_roots") {
		q.Set("tail_roots", "20")
	}
	_, page, ok := parseTaskPage(q, m.ProjectID)
	if !ok {
		mobileError(w, 400, "invalid_sync_query")
		return
	}
	sample, err := s.sampleMobile(m.ProjectID)
	if err != nil {
		mobileFailure(w, err)
		return
	}
	for attempt := 0; attempt < 2; attempt++ {
		snap, err := s.store.ReadMobileSync(r.Context(), m, store.MobileSyncOptions{TaskPageOptions: page, RefreshRootIDs: q["refresh_root_id"], HistoryEpoch: q.Get("history_epoch"), Pending: sample.pending})
		if err != nil {
			mobileFailure(w, err)
			return
		}
		live, err := s.sampleMobile(m.ProjectID)
		if err != nil {
			mobileFailure(w, err)
			return
		}
		dirty := sample.active != live.active || !maps.Equal(sample.refs, live.refs)
		if dirty && attempt == 0 {
			sample = live
			continue
		}
		for i := range snap.Tasks {
			t := &snap.Tasks[i]
			if s.engine != nil {
				s.engine.TaskView(t)
			}
			applyPlanState(t, snap.Plans[t.ID])
			if slices.Contains(live.pending[t.ID], "approval") {
				t.Phase = "waiting_approval"
			}
			if phase := snap.Cleanup[t.ID]; phase != "" {
				t.Phase = phase
			}
		}
		overlay := mobileOverlay{Epoch: mobileRuntimeEpoch, Revision: live.revision, ObservedAt: live.at, Dirty: dirty}
		raw, err := encodeMobileSync(m, snap, overlay)
		if err != nil {
			mobileFailure(w, err)
			return
		}
		writeNegotiatedJSON(w, r, 200, encodedJSON(raw))
		return
	}
}

func projectTurn(snap *store.MobileSnapshot, id string) mobileTurn {
	turn := mobileTurn{RootID: id, ThroughEventID: snap.ThroughEventID, Events: mobileProjection(snap.OrderedEvents(id)), Gaps: append([]store.MobileGap{}, snap.Gaps[id]...)}
	for _, e := range turn.Events {
		if e.Type == "mobile_event_omitted" {
			turn.Gaps = append(turn.Gaps, store.MobileGap{FirstID: e.FirstID, LastID: e.ID, Reason: "event_omitted"})
		}
	}
	turn.Complete = len(turn.Gaps) == 0
	return turn
}

const mobileWireLimit = 10 << 20

// Required roots survive a page cut even if they originally fell inside the
// window. Only a contiguous navigation prefix contributes to page ordinals.
func encodeMobileSync(m store.MobileScope, snap *store.MobileSnapshot, overlay mobileOverlay) ([]byte, error) {
	turns := map[string]mobileTurn{}
	tasks := map[string][]core.Task{}
	taskSizes := map[string]int{}
	for _, t := range snap.Tasks {
		id := snap.RootByTask[t.ID]
		tasks[id] = append(tasks[id], t)
		b, err := json.Marshal(t)
		if err != nil {
			return nil, err
		}
		taskSizes[id] += len(b) + 1
	}
	dto, wire := 0, 0
	add := func(id string) error {
		if _, ok := turns[id]; ok {
			return nil
		}
		if taskSizes[id] > 8<<20 {
			return store.ErrTurnTooLarge
		}
		turn := projectTurn(snap, id)
		raw, err := json.Marshal(turn)
		if err != nil {
			return err
		}
		if len(raw)+taskSizes[id] > mobileWireLimit {
			return store.ErrTurnTooLarge
		}
		dto += taskSizes[id]
		wire += len(raw) + taskSizes[id]
		if dto > 8<<20 || wire > mobileWireLimit {
			return &store.MobileWindowError{Roots: snap.Required}
		}
		turns[id] = turn
		return nil
	}
	for _, root := range snap.Required {
		if err := add(root.RootID); err != nil {
			return nil, err
		}
	}
	n := 0
	for _, id := range snap.Window {
		if err := add(id); err != nil {
			break
		}
		n++
	}
	for {
		body := mobileSync{mobileOpen: mobileOpen{1, snap.MobileHistory, m}, ThroughEventID: snap.ThroughEventID, Window: store.ConversationTaskPage{Tasks: []core.Task{}, Page: snap.Page, Scope: snap.Scope}, Runtime: overlay, PinnedTurns: []mobilePin{}, Turns: []mobileTurn{}}
		body.Runtime.Tasks = []mobileTaskState{}
		inPage := map[string]bool{}
		included := map[string]bool{}
		page := &body.Window.Page
		for _, id := range snap.Window[:n] {
			inPage[id] = true
			included[id] = true
			r := snap.Roots[id]
			if page.FirstOrdinal == 0 || r.Ordinal < page.FirstOrdinal {
				page.FirstOrdinal = r.Ordinal
				page.FirstRootID = id
			}
			if page.LastRootID == "" || r.Ordinal > snap.Roots[page.LastRootID].Ordinal {
				page.LastRootID = id
			}
		}
		if n > 0 {
			page.RootCount = n
			page.HasBefore = page.FirstOrdinal > 1
			page.HasAfter = page.FirstOrdinal+n-1 < snap.Scope.TotalRoots
		}
		for _, root := range snap.Required {
			if !inPage[root.RootID] {
				body.PinnedTurns = append(body.PinnedTurns, mobilePin{root, tasks[root.RootID]})
				included[root.RootID] = true
			}
		}
		for _, t := range snap.Tasks {
			id := snap.RootByTask[t.ID]
			if !included[id] {
				continue
			}
			if inPage[id] {
				body.Window.Tasks = append(body.Window.Tasks, t)
			}
			if id == t.ID {
				body.Turns = append(body.Turns, turns[id])
			}
			body.Runtime.Tasks = append(body.Runtime.Tasks, mobileTaskState{t.ID, t.RunID, t.Phase, t.PlanState})
		}
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		if len(raw) < mobileWireLimit {
			return append(raw, '\n'), nil
		}
		if n <= 1 {
			if len(snap.Required) <= 1 {
				return nil, store.ErrTurnTooLarge
			}
			return nil, &store.MobileWindowError{Roots: snap.Required}
		}
		n--
	}
}
