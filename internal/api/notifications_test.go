package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/credentialhost"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
	"botsteam/internal/remoteaccess"
	"botsteam/internal/remotessh"
	"botsteam/internal/store"
)

const notificationFixturePath = "/api/notifications"
const notificationReceiptPath = notificationFixturePath + "/receipt"

func notificationMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newNotificationFixture(t *testing.T, beforeEngine ...func(*store.Store)) (*Server, *store.Store, *permissions.Broker) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "workbench.db"))
	notificationMust(t, err)
	t.Cleanup(func() { _ = db.Close() })
	notificationMust(t, db.InitTaskNotifications(context.Background()))
	for _, setup := range beforeEngine {
		setup(db)
	}
	eng := engine.NewEngine(db, engine.Options{PiPath: "/nonexistent/notification-test", SessionDir: dir})
	t.Cleanup(func() { _ = eng.Close(context.Background()) })
	s := NewServer(db, eng, nil)
	broker := permissions.New(10*time.Second, nil)
	s.ConfigureServices(Services{Permissions: broker})
	return s, db, broker
}

func notifyLocal(s *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:8099"+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Authorization", "Bearer "+s.LoginToken())
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func notifyPost(s *Server, path string, data any) *httptest.ResponseRecorder {
	body, _ := json.Marshal(data)
	return notifyLocal(s, "POST", path, string(body))
}

func readNotificationInbox(t *testing.T, w *httptest.ResponseRecorder) notificationInbox {
	t.Helper()
	var p notificationInbox
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &p) != nil ||
		p.Version != 1 || !notificationHexID(p.ServerID) || p.Items == nil || p.ReadIDs == nil || p.IgnoredIDs == nil || p.Pending == nil || p.Presence.Viewing == nil {
		t.Fatalf("bad inbox: %d %s", w.Code, w.Body.String())
	}
	return p
}

func notifyGet(t *testing.T, s *Server, cursor string) notificationInbox {
	t.Helper()
	path := notificationFixturePath
	if cursor != "" {
		path += "?cursor=" + cursor
	}
	return readNotificationInbox(t, notifyLocal(s, "GET", path, ""))
}

func notifyResult(db *store.Store, id string) error {
	ctx := context.Background()
	if err := db.CreateTask(ctx, &core.Task{ID: id, ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Mode: core.ModeDirect, Title: "private-title /absolute/path", Description: "private-body"}); err != nil {
		return err
	}
	return db.UpdateTaskStatus(ctx, id, core.TaskFailed)
}

func TestNotificationsAPIReceiptsAndReconciliation(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	empty := notifyGet(t, s, "")
	if !empty.Reset || !strings.HasSuffix(empty.Cursor, ":0") || empty.RetainedFrom != empty.Cursor {
		t.Fatalf("empty baseline = %+v", empty.NotificationResults)
	}
	notificationMust(t, notifyResult(db, "seen-result"))
	seen := notifyGet(t, s, empty.Cursor)
	if len(seen.Items) != 1 || seen.Items[0].EmployeeID != "bot_frontend" {
		t.Fatalf("result not delivered: %+v", seen.NotificationResults)
	}
	ra := seen.Items[0].ID
	result := func(state, id string) *httptest.ResponseRecorder {
		return notifyPost(s, notificationReceiptPath, map[string]string{"server_id": seen.ServerID, "id": id, "state": state})
	}
	check := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("want %d for %s; got %d", want, w.Body.String(), w.Code)
		}
	}
	check(result("read", ra), 200)
	check(result("read", ra), 200)
	// A fresh client establishes its own baseline without writing any shared receipts.
	fresh := notifyGet(t, s, "")
	if fresh.Cursor != ra || !fresh.Reset || len(fresh.Items) != 0 || !slices.Equal(fresh.ReadIDs, []string{ra}) {
		t.Fatalf("fresh baseline = %+v", fresh.NotificationResults)
	}
	check(result("ignored", ra), 200)
	check(result("ignored", ra), 200)
	check(result("read", ra), 200)
	p := notifyGet(t, s, ra)
	if len(p.Items) != 0 || len(p.ReadIDs) != 0 || !slices.Equal(p.IgnoredIDs, []string{ra}) {
		t.Fatalf("empty result page lost receipt state: %+v", p.NotificationResults)
	}
	notificationMust(t, notifyResult(db, "second-seen-result"))
	cut := notifyGet(t, s, ra).Cursor
	batch := map[string]any{"server_id": seen.ServerID, "through_cursor": cut, "state": "read", "action_ids": []string{"q:stale"}}
	done := make(chan error, 1)
	go func() { done <- notifyResult(db, "concurrent-result") }()
	check(notifyPost(s, notificationReceiptPath, batch), 200)
	notificationMust(t, <-done)
	check(notifyPost(s, notificationReceiptPath, batch), 200)
	p = notifyGet(t, s, ra)
	if len(p.Items) != 2 || p.Items[1].TaskID != "concurrent-result" || !slices.Equal(p.ReadIDs, []string{cut}) || !slices.Equal(p.IgnoredIDs, []string{ra}) || len(p.Pending) != 0 {
		t.Fatalf("batch crossed cutoff or revived a stale item: %+v", p)
	}
	full := notifyLocal(s, "GET", notificationFixturePath+"?cursor="+empty.Cursor, "")
	if strings.Contains(full.Body.String(), "private-") || strings.Contains(full.Body.String(), "/absolute/path") || len(readNotificationInbox(t, full).Items) != 3 {
		t.Fatalf("unsafe/incomplete journal: %s", full.Body.String())
	}
	check(result("read", strings.Repeat("9", 32)+":1"), 409)
	check(result("read", strings.Split(cut, ":")[0]+":9223372036854775807"), 409)
	check(notifyPost(s, notificationReceiptPath, map[string]string{"server_id": strings.Repeat("0", 32), "id": ra, "state": "read"}), 409)
	for _, query := range []string{"?cursor=", "?cursor=" + ra + "&cursor=" + ra, "?project_id=p", "?cursor=%zz", "?cursor=1"} {
		check(notifyLocal(s, "GET", notificationFixturePath+query, ""), 400)
	}
	for _, body := range []string{
		`{"id":"q:q","state":"ignored"}`,
		`{"id":"q:q","state":"resolve"}`,
		`{"id":"q:q","through_cursor":"" ,"state":"read"}`,
		`{"id":"q:q","action_ids":[],"state":"read"}`,
		`{"id":"q:q","id":"q:r","state":"read"}`,
		`{"id":"q:q","recipient":"another","state":"read"}`,
		`{"id":"q:q","state":"read","through_cursor":null}`,
	} {
		check(notifyLocal(s, "POST", notificationReceiptPath, `{"server_id":"`+seen.ServerID+`",`+body[1:]), 400)
	}
	check(notifyLocal(s, "GET", notificationReceiptPath, ""), 405)
}

func TestNotificationsAPILiveActionsAndFailedSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	root := &core.Task{ID: "loop-root"}
	job := &core.LoopJob{ProjectID: "proj_botsteam", Goal: "private-loop-goal /absolute/plan", EmployeeID: "bot_frontend", RunMode: core.ModeDirect, Mode: "interval", IntervalSeconds: 60, Status: "active", NextRunAt: time.Now().Add(time.Hour)}
	s, db, broker := newNotificationFixture(t, func(db *store.Store) {
		project, err := db.GetProject(ctx, job.ProjectID)
		notificationMust(t, err)
		project.RootPath = t.TempDir()
		job.RootPath = project.RootPath
		notificationMust(t, db.UpsertProject(ctx, project))
		emp, err := db.GetEmployee(ctx, job.EmployeeID)
		notificationMust(t, err)
		emp.ProviderID, emp.ModelID = "fixture", "fixture"
		notificationMust(t, db.UpsertEmployee(ctx, emp))
		notificationMust(t, db.CreateLoopJob(ctx, job))
		notificationMust(t, db.StartLoopIteration(ctx, job, root, job.NextRunAt))
		notificationMust(t, db.UpdateTaskStatus(ctx, root.ID, core.TaskFailed))
		_, err = db.RecordEvent(ctx, root.ID, "", "loop_outcome", "BLOCKED")
		notificationMust(t, err)
	})
	notificationMust(t, s.engine.DispatchLoops(ctx, time.Now()))
	job, err := db.GetLoopJob(ctx, job.ID)
	notificationMust(t, err)
	vault := credentialhost.New()
	s.ConfigureServices(Services{Permissions: broker, Remote: &RemoteService{opts: remotessh.Options{Credentials: vault}}})
	start := notifyGet(t, s, "")
	if len(start.Pending) != 1 || start.Pending[0].Kind != "loop_waiting" || start.Pending[0].ID != "l:"+job.ID+":"+root.ID {
		t.Fatalf("blocked loop missing: %+v", start.Pending)
	}
	run := permissions.Run{RunID: "permission-run", TaskID: root.ID, ProjectID: "other-ref", EmployeeID: "other-ref"}
	token, release := broker.Register(ctx, run)
	defer release()
	run, err = broker.Lookup(token)
	notificationMust(t, err)
	pResult := make(chan error, 1)
	go func() { pResult <- broker.Ask(ctx, run, "shell", "/absolute/resource", "private-permission-reason") }()
	askCredential := func() <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := vault.Ask(ctx, credentialhost.Prompt{RunID: "credential-run", Command: "private-command /absolute/path", Scope: credentialhost.Scope{Host: "private-host", Port: 22, User: "private-user", HostKey: "private-key", Kind: "sudo-password"}})
			done <- err
		}()
		return done
	}
	cResult := askCredential()
	var pair notificationInbox
	for ctx.Err() == nil {
		pair = notifyGet(t, s, start.Cursor)
		if len(pair.Pending) == 2 && pair.Pending[0].Kind == "credential_pending" && pair.Pending[1].Kind == "permission_pending" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if len(pair.Pending) != 2 || pair.Pending[1].Kind != "permission_pending" {
		t.Fatalf("concrete pending did not replace independent Loop entry: %+v", pair.Pending)
	}
	cred, permission := pair.Pending[0], pair.Pending[1]
	if cred.Kind != "credential_pending" || cred.TaskID != "" || cred.ProjectID != "" || cred.ConversationID != "" || permission.TaskID != root.ID || permission.ProjectID != job.ProjectID || permission.ConversationID != job.ConversationID || permission.LoopID != job.ID {
		t.Fatalf("bad routing refs: %+v", pair.Pending)
	}
	post := func(path string, body any) {
		t.Helper()
		w := notifyPost(s, path, body)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	markPermission := map[string]string{"server_id": start.ServerID, "id": permission.ID, "state": "read"}
	post(notificationReceiptPath, markPermission)
	post(notificationReceiptPath, markPermission)
	before := notifyGet(t, s, pair.Cursor)
	if len(before.Pending) != 2 || !before.Pending[1].Read {
		t.Fatalf("read was treated as resolved: %+v", before.Pending)
	}
	// Failed source reads are not successful empty snapshots, and don't GC receipts.
	s.ConfigureServices(Services{Remote: s.services.Remote})
	if w := notifyLocal(s, "GET", notificationFixturePath, ""); w.Code != 503 || strings.Contains(w.Body.String(), `"pending"`) {
		t.Fatalf("failed snapshot looked authoritative: %d %s", w.Code, w.Body.String())
	}
	s.ConfigureServices(Services{Permissions: broker, Remote: s.services.Remote})
	if !notifyGet(t, s, pair.Cursor).Pending[1].Read {
		t.Fatal("failed snapshot discarded the existing read marker")
	}
	// A second credential arrives after the user sees the first one. A batch
	// through the old cursor marks only the submitted action ID.
	concurrentResult := askCredential()
	var concurrent notificationAction
	for ctx.Err() == nil && concurrent.ID == "" {
		for _, p := range notifyGet(t, s, pair.Cursor).Pending {
			if p.Kind == "credential_pending" && p.ID != cred.ID {
				concurrent = p
			}
		}
		if concurrent.ID == "" {
			time.Sleep(time.Millisecond)
		}
	}
	if concurrent.ID == "" {
		t.Fatal("concurrent credential request did not appear")
	}
	batch := map[string]any{"server_id": start.ServerID, "through_cursor": pair.Cursor, "state": "read", "action_ids": []string{cred.ID}}
	post(notificationReceiptPath, batch)
	post(notificationReceiptPath, batch)
	for _, p := range notifyGet(t, s, pair.Cursor).Pending {
		if p.Kind == "credential_pending" && p.Read != (p.ID == cred.ID) {
			t.Fatalf("batch read beyond submitted action snapshot: %+v", p)
		}
	}
	privacy := notifyLocal(s, "GET", notificationFixturePath, "").Body.String()
	for _, private := range []string{"private-", "/absolute/", `"secret"`, `"command"`, `"last_error"`} {
		if strings.Contains(privacy, private) {
			t.Fatalf("unsafe reference payload: %s", privacy)
		}
	}
	post("/api/permissions/"+permission.SourceID+"/resolve", map[string]any{"allow": true, "scope": "once"})
	notificationMust(t, <-pResult)
	post("/api/ssh/credentials/requests/"+cred.SourceID, map[string]any{"secret": "fixture-only"})
	notificationMust(t, <-cResult)
	post("/api/ssh/credentials/requests/"+concurrent.SourceID, map[string]any{"secret": "fixture-only"})
	notificationMust(t, <-concurrentResult)
	post(notificationReceiptPath, markPermission) // stale click is a success, not a re-created item
	if p := notifyGet(t, s, pair.Cursor); len(p.Pending) != 1 || p.Pending[0].ID != start.Pending[0].ID || p.Pending[0].Read {
		t.Fatalf("only the actual blocked plan should remain: %+v", p.Pending)
	}
	post("/api/loops/"+job.ID, map[string]any{"revision": job.Revision, "active": true})
	if after := notifyGet(t, s, pair.Cursor); len(after.Pending) != 0 {
		t.Fatalf("resolved actions were retained: %+v", after.Pending)
	}
}

func TestNotificationsPresenceAuthenticationAndExpiry(t *testing.T) {
	s, _, broker := newNotificationFixture(t)
	remote, err := remoteaccess.New(filepath.Join(t.TempDir(), "remote.json"))
	notificationMust(t, err)
	on := true
	origin := "https://workbench.example.test"
	conf, err := remote.Configure(remote.View().Revision, &on, &origin, false)
	notificationMust(t, err)
	_, err = remote.ConfigureLAN(conf.Revision, true)
	notificationMust(t, err)
	offer, err := remote.OpenPairing("Computer", origin)
	notificationMust(t, err)
	paired, device, err := remote.Redeem(offer.Code, "Phone")
	notificationMust(t, err)
	s.ConfigureServices(Services{Permissions: broker, RemoteAccess: remote})
	now := time.Now()
	s.notificationPresence.now = func() time.Time { return now }
	boot := notifyGet(t, s, "")
	client := strings.Repeat("a", 32)
	body := func(fg, recent bool, convo, emp string) string {
		return fmt.Sprintf(`{"server_id":%q,"client_id":%q,"foreground":%t,"recent_input":%t,"project_id":"proj_botsteam","conversation_id":%q,"employee_id":%q}`, boot.ServerID, client, fg, recent, convo, emp)
	}
	call := func(method, endpoint, base, peer, cookieName, cookie, csrf, raw string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, base+endpoint, strings.NewReader(raw))
		r.RemoteAddr = peer
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: cookie})
		}
		if csrf != "" {
			r.Header.Set("X-Botsteam-CSRF", csrf)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	local := func(cookie, csrf string) *httptest.ResponseRecorder {
		return call("POST", notificationPresencePath, "http://localhost:8099", "127.0.0.1:1111", "botsteam_session", cookie, csrf, body(true, true, "chat_1", ""))
	}
	if w := local("", ""); w.Code != 401 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := local(s.security.session, ""); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	cookie, identity, err := remote.LoginWith("workbench.example.test", paired, false)
	notificationMust(t, err)
	phone := func(csrf, raw string) *httptest.ResponseRecorder {
		return call("POST", notificationPresencePath, origin, "192.168.1.10:1234", remoteCookieName, cookie, csrf, raw)
	}
	if w := phone("", body(true, true, "chat_2", "")); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := phone(identity.CSRF, body(true, true, "chat_2", "bot_fallback")); w.Code != 200 || !strings.Contains(w.Body.String(), `"ttl_seconds":30`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if presence := notifyGet(t, s, boot.Cursor).Presence; presence.DesktopActive || !slices.Equal(presence.Viewing, []notificationView{{"proj_botsteam", "chat_2", ""}}) {
		t.Fatalf("remote client claimed desktop or used wrong focus: %+v", presence)
	}
	if w := local(s.security.session, s.security.csrf); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if p := notifyGet(t, s, boot.Cursor).Presence; !p.DesktopActive || len(p.Viewing) != 2 || p.Viewing[0].ConversationID == p.Viewing[1].ConversationID {
		t.Fatalf("focus merged two sessions: %+v", p)
	}
	if w := phone(identity.CSRF, body(false, false, "", "")); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if p := notifyGet(t, s, boot.Cursor).Presence; !p.DesktopActive || len(p.Viewing) != 1 || p.Viewing[0].ConversationID != "chat_1" {
		t.Fatalf("remote background removed local lease: %+v", p)
	}
	if w := phone(identity.CSRF, body(true, false, "", "bot_fallback")); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if p := notifyGet(t, s, boot.Cursor).Presence; !slices.Contains(p.Viewing, notificationView{"proj_botsteam", "", "bot_fallback"}) {
		t.Fatalf("legacy employee fallback missing: %+v", p)
	}
	lanHost := "192.168.1.5:8099"
	lanCookie, lanIdentity, err := remote.LoginWith(lanHost, paired, false)
	notificationMust(t, err)
	lan := func(method, path, body string) *httptest.ResponseRecorder {
		return call(method, path, "http://"+lanHost, "192.168.1.10:1234", remoteCookieName, lanCookie, lanIdentity.CSRF, body)
	}
	readNotificationInbox(t, lan("GET", notificationFixturePath, ""))
	if w := lan("POST", "/api/ssh/credentials/requests/fixture", `{"secret":"fixture-only"}`); w.Code != 403 {
		t.Fatal("credential write was not blocked on cleartext LAN", w.Code, w.Body.String())
	}
	notificationMust(t, remote.Revoke(device.ID))
	if w := phone(identity.CSRF, body(true, true, "chat_2", "")); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if p := notifyGet(t, s, boot.Cursor).Presence; !p.DesktopActive || len(p.Viewing) != 1 {
		t.Fatalf("revoked device's focus persisted: %+v", p)
	}
	now = now.Add(29 * time.Second)
	if p := notifyGet(t, s, boot.Cursor).Presence; !p.DesktopActive {
		t.Fatal("lease expired before deadline")
	}
	now = now.Add(time.Second)
	if p := notifyGet(t, s, boot.Cursor).Presence; p.DesktopActive || len(p.Viewing) != 0 {
		t.Fatalf("lease survived its deadline: %+v", p)
	}
	w := notifyLocal(s, "POST", notificationPresencePath, body(true, true, "", ""))
	if p := notifyGet(t, s, boot.Cursor).Presence; w.Code != 200 || !p.DesktopActive || len(p.Viewing) != 0 {
		t.Fatalf("active settings screen was mistaken for a conversation: %+v, %d", p, w.Code)
	}
}

func TestNotificationsExactReadBatch(t *testing.T) {
	s, db, _ := newNotificationFixture(t)
	base := notifyGet(t, s, "")
	for _, id := range []string{"chat-a-1", "chat-b", "chat-a-2", "later"} {
		notificationMust(t, notifyResult(db, id))
	}
	page := notifyGet(t, s, base.Cursor)
	post := func(ids []string, status int) {
		t.Helper()
		w := notifyPost(s, notificationReceiptPath, map[string]any{"server_id": page.ServerID, "result_ids": ids, "state": "read"})
		if w.Code != status {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
	}
	a, b := page.Items[0].ID, page.Items[2].ID
	post([]string{a, strings.Repeat("0", 32) + ":2"}, 409)
	post([]string{a, "invalid"}, 400)
	post([]string{}, 400)
	if len(notifyGet(t, s, page.Cursor).ReadIDs) != 0 {
		t.Fatal("invalid batch partially applied")
	}
	post([]string{a, b}, 200)
	post([]string{a, b}, 200)
	if ids := notifyGet(t, s, page.Cursor).ReadIDs; !slices.Equal(ids, []string{a, b}) {
		t.Fatal(ids)
	}
	for _, extra := range []map[string]any{{"id": a}, {"through_cursor": page.Cursor}, {"state": "ignored"}} {
		body := map[string]any{"server_id": page.ServerID, "result_ids": []string{a}, "state": "read"}
		for k, v := range extra {
			body[k] = v
		}
		if w := notifyPost(s, notificationReceiptPath, body); w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
}
