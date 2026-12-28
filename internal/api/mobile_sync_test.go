package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/store"
)

func mobileTestTask(t *testing.T, db *store.Store, id, employee string) *core.Task {
	t.Helper()
	task := &core.Task{ID: id, Title: id, AssignedEmployeeID: employee, ProjectID: "proj_botsteam", Mode: core.ModeDirect, Channel: core.ChannelDirect}
	notificationMust(t, db.CreateTask(t.Context(), task))
	return task
}

const mobileTestScope = "v=1&project_id=proj_botsteam&channel=direct&conversation_id=&direct_employee_id=bot_frontend"

func TestMobileSyncAndThinking(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx := t.Context()
	a := mobileTestTask(t, db, "a", "bot_frontend")
	b := mobileTestTask(t, db, "b", "bot_reviewer")
	session := notifyLocal(s, "GET", "/api/session", "")
	var capabilities struct {
		Sync mobileCapabilities `json:"mobile_sync"`
	}
	notificationMust(t, json.Unmarshal(session.Body.Bytes(), &capabilities))
	caps := capabilities.Sync
	if !slices.Equal(caps.Versions, []int{1}) || len(caps.Features) != 5 || caps.HistoryEpoch == "" || caps.ServerInstanceID == "" {
		t.Fatal(session.Body.String())
	}
	add := func(task, kind, text string) int64 {
		ev, err := db.RecordEvent(ctx, task, "run", kind, text)
		notificationMust(t, err)
		return ev.ID
	}
	first := add(a.ID, "text_delta", " abc ")
	last := add(a.ID, "text_delta", "\nλ")
	thought := add(a.ID, "thinking_delta", "😃")
	end := add(a.ID, "thinking_delta", "private")
	add(a.ID, "tool_execution_end", `{"toolName":"shell","toolCallId":"call","output":"confidential","env":{"KEY":"value"}}`)
	high := add(b.ID, "text_delta", "outsider")
	request := func(path string, status int, code string) *httptest.ResponseRecorder {
		t.Helper()
		w := notifyLocal(s, "GET", path, "")
		if w.Code != status || code != "" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`) {
			t.Fatalf("%s %d %.500s", path, w.Code, w.Body.String())
		}
		return w
	}
	path := "/api/mobile/sync?" + mobileTestScope
	w := request(path, 200, "")
	var body mobileSync
	notificationMust(t, json.Unmarshal(w.Body.Bytes(), &body))
	if body.SyncVersion != 1 || body.MobileHistory != caps.MobileHistory || body.ScopeKey.DirectEmployeeID != "bot_frontend" || body.ThroughEventID != high || len(body.Window.Tasks) != 1 || len(body.Turns) != 1 || !body.Turns[0].Complete || body.Runtime.Revision == 0 || body.Runtime.Epoch == "" || body.PinnedTurns == nil {
		t.Fatal(w.Body.String())
	}
	for _, secret := range []string{"outsider", "confidential", "private", "KEY"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatal(secret)
		}
	}
	events := body.Turns[0].Events
	if len(events) != 3 || events[0].ID != last || events[0].FirstID != first || events[0].Payload != " abc \nλ" || events[0].MergedCount != 2 || events[1].Type != "thinking_summary" || !strings.Contains(events[2].Payload, `"toolCallId":"call"`) {
		t.Fatal(events)
	}
	var summary thinkingSummary
	notificationMust(t, json.Unmarshal([]byte(events[1].Payload), &summary))
	if summary != (thinkingSummary{thought, end, 9, true}) {
		t.Fatal(summary)
	}
	detail := fmt.Sprintf("/api/mobile/thinking?%s&task_id=a&run_id=run&first_event_id=%d&last_event_id=%d&after_id=0&history_epoch=%s", mobileTestScope, thought, end, caps.HistoryEpoch)
	var page mobileThinkingPage
	notificationMust(t, json.Unmarshal(request(detail, 200, "").Body.Bytes(), &page))
	if len(page.Events) != 2 || page.Events[1].Payload != "private" || page.NextAfterID != end || page.HasMore || !page.Available {
		t.Fatal(page)
	}
	for _, invalid := range []string{strings.Replace(detail, "run_id=run", "run_id=other", 1), strings.Replace(detail, "bot_frontend", "bot_reviewer", 1), strings.Replace(detail, fmt.Sprint("first_event_id=", thought), fmt.Sprint("first_event_id=", last), 1)} {
		request(invalid, 410, "thinking_unavailable")
	}
	for _, suffix := range []string{"&v=1", "&project_id=else", "&tail_roots=0", "&tail_roots=101", "&around_task_id=a&before_root_id=a", "&other=1", "&tail_roots=%zz", strings.Repeat("&refresh_root_id=a", 33)} {
		request(path+suffix, 400, "invalid_sync_query")
	}
	request("/api/mobile/sync", 400, "unsupported_sync_version")
	request("/api/mobile/sync?v=2", 400, "unsupported_sync_version")
	request(strings.Replace(path, "channel=direct", "channel=project", 1), 400, "invalid_scope")
	request(path+"&history_epoch=old", 409, "history_epoch_changed")
	request(path+"&refresh_root_id=b", 404, "anchor_not_found")
	request(path+"&around_task_id=b", 404, "anchor_not_found")
	request(strings.Replace(path, "proj_botsteam", "unknown", 1), 404, "scope_not_found")
}

func TestMobileProjectionBarriers(t *testing.T) {
	event := func(id int64, kind, run, text string) core.Event {
		return core.Event{ID: id, Type: kind, RunID: run, TaskID: "task", Payload: text, CreatedAt: time.Unix(id, 0)}
	}
	var events []core.Event
	for i := int64(1); i <= 129; i++ {
		events = append(events, event(i, "text_delta", "run", "\n"))
	}
	events = append(events, event(130, "text_delta", "other", "r"), event(132, "text_delta", "other", "g"), event(133, "steer_applied", "other", "{}"), event(134, "text_delta", "other", "a"), event(135, "text_delta", "", "b"), event(136, "text_delta", "", "c"), event(137, "text_delta", "r", strings.Repeat("x", 32<<10)), event(138, "text_delta", "r", "d"), event(139, "message_end", "r", strings.Repeat("x", 512<<10)))
	got := mobileProjection(events)
	if len(got) != 11 || got[0].FirstID != 1 || got[0].ID != 128 || got[0].MergedCount != 128 || !got[0].FirstCreatedAt.Equal(events[0].CreatedAt) || got[10].Type != "mobile_event_omitted" {
		t.Fatal(len(got), got[0])
	}
	for _, e := range got[1:] {
		if e.FirstID != e.ID || e.MergedCount != 1 {
			t.Fatal(e.ID)
		}
	}
}
func TestMobileWindowBudgetAndOrdinals(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	ctx := t.Context()
	scope := store.MobileScope{ProjectID: "proj_botsteam", Channel: "direct", DirectEmployeeID: "bot_frontend"}
	for _, id := range []string{"a", "b", "c", "d"} {
		task := mobileTestTask(t, db, id, "bot_frontend")
		notificationMust(t, db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
	}
	snap, err := db.ReadMobileSync(ctx, scope, store.MobileSyncOptions{TaskPageOptions: store.TaskPageOptions{TailRoots: 3, AroundTaskID: "b"}, RefreshRootIDs: []string{"d"}})
	notificationMust(t, err)
	for i := range snap.Tasks {
		snap.Tasks[i].Description = strings.Repeat("<", 400000)
	}
	raw, err := encodeMobileSync(scope, snap, mobileOverlay{})
	notificationMust(t, err)
	var page mobileSync
	notificationMust(t, json.Unmarshal(raw, &page))
	p := page.Window.Page
	if len(raw) > mobileWireLimit || p.FirstRootID != "b" || p.LastRootID != "c" || p.FirstOrdinal != 2 || !p.HasBefore || !p.HasAfter || len(page.PinnedTurns) != 1 || page.PinnedTurns[0].RootID != "d" || len(page.Turns) != 3 {
		t.Fatal(p)
	}
	for i := range snap.Tasks {
		snap.Tasks[i].Description = strings.Repeat("<", 750000)
	}
	_, err = encodeMobileSync(scope, snap, mobileOverlay{})
	var over *store.MobileWindowError
	if !errors.As(err, &over) || len(over.Roots) != 2 {
		t.Fatal(err)
	}
	for i := range snap.Tasks {
		snap.Tasks[i].Description = strings.Repeat("<", 1500000)
	}
	_, err = encodeMobileSync(scope, snap, mobileOverlay{})
	if !errors.Is(err, store.ErrTurnTooLarge) {
		t.Fatal(err)
	}
	w := notifyLocal(s, "GET", "/api/mobile/sync?"+mobileTestScope+"&before_root_id=a", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"tasks":[]`) {
		t.Fatal(w.Body.String())
	}
}

func TestMobileThinkingPages(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	task := mobileTestTask(t, db, "think", "bot_frontend")
	ctx := t.Context()
	h, err := db.MobileHistory(ctx)
	notificationMust(t, err)
	for _, size := range []int{10, 4096} {
		var first, last int64
		for i := range 130 {
			e, err := db.RecordEvent(ctx, task.ID, "run", "reasoning_delta", strings.Repeat("x", size))
			notificationMust(t, err)
			if i == 0 {
				first = e.ID
			}
			last = e.ID
		}
		after := int64(0)
		count := 0
		for after < last {
			path := fmt.Sprintf("/api/mobile/thinking?%s&history_epoch=%s&task_id=think&run_id=run&first_event_id=%d&last_event_id=%d&after_id=%d", mobileTestScope, h.HistoryEpoch, first, last, after)
			w := notifyLocal(s, "GET", path, "")
			var page mobileThinkingPage
			notificationMust(t, json.Unmarshal(w.Body.Bytes(), &page))
			if w.Code != 200 || len(page.Events) > 128 || len(page.Events) == 0 || w.Body.Len() > 256<<10 || page.HasMore != (page.NextAfterID < last) || page.NextAfterID <= after {
				t.Fatal(w.Code, w.Body.Len(), page.NextAfterID)
			}
			for _, e := range page.Events {
				if e.ID != first+int64(count) || len(e.Payload) != size {
					t.Fatal(e.ID, count)
				}
				count++
			}
			after = page.NextAfterID
		}
		if count != 130 {
			t.Fatal(count)
		}
	}
}

func TestMobileWireBudget(t *testing.T) {
	_, db, _ := newNotificationFixture(t)
	ctx := t.Context()
	scope := store.MobileScope{ProjectID: "proj_botsteam", Channel: "direct", DirectEmployeeID: "bot_frontend"}
	for _, id := range []string{"a", "b"} {
		task := mobileTestTask(t, db, id, "bot_frontend")
		notificationMust(t, db.UpdateTaskStatus(ctx, task.ID, core.TaskCompleted))
	}
	snap, err := db.ReadMobileSync(ctx, scope, store.MobileSyncOptions{})
	notificationMust(t, err)
	payload := strings.Repeat("x", 400<<10)
	for _, id := range []string{"a", "b"} {
		for i := range 14 {
			snap.Events[id] = append(snap.Events[id], core.Event{ID: int64(i + 1), Type: "reply", TaskID: id, Payload: payload})
		}
	}
	raw, err := encodeMobileSync(scope, snap, mobileOverlay{})
	notificationMust(t, err)
	var sync mobileSync
	notificationMust(t, json.Unmarshal(raw, &sync))
	if len(raw) > mobileWireLimit || len(sync.Turns) != 1 || !sync.Window.Page.HasBefore || sync.Window.Page.FirstOrdinal != 2 || len(sync.Turns[0].Events) != 14 {
		t.Fatal(len(raw), sync.Window.Page)
	}
}
