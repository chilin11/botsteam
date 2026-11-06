package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRemotePairingEndToEnd(t *testing.T) {
	srv, m, local := remoteFixture(t)
	if w := serve(srv, local("POST", "/api/remote-access/pairing", nil)); w.Code != 409 {
		t.Fatal("pairing must require remote access and an HTTPS address", w.Code)
	}
	enableRemote(t, m)
	raw, _ := json.Marshal(map[string]any{"revision": m.View().Revision, "public_url": "https://bots.example.com"})
	if w := serve(srv, local("PUT", "/api/remote-access", bytes.NewReader(raw))); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	w := serve(srv, local("POST", "/api/remote-access/pairing", nil))
	var offer struct {
		Code      string `json:"code"`
		ExpiresAt int64  `json:"expires_at"`
		Link      string `json:"link"`
		QR        struct {
			Size int      `json:"size"`
			Rows []string `json:"rows"`
		} `json:"qr"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &offer) != nil || len(offer.Code) != 6 || offer.QR.Size < 21 || len(offer.QR.Rows) != offer.QR.Size || len(offer.QR.Rows[0]) != offer.QR.Size {
		t.Fatal("bad pairing offer", w.Code, w.Body.String())
	}
	if offer.ExpiresAt-time.Now().UnixMilli() > int64(2*time.Minute/time.Millisecond)+1000 {
		t.Fatal("pairing window longer than two minutes")
	}
	link, _ := url.Parse(offer.Link)
	fragment, _ := url.ParseQuery(link.Fragment)

	// The landing page passes the sign-in gate (the fixture web FS only has
	// index.html, so the file server answers 404 rather than a login redirect).
	allowed := func(code int) bool { return code != 303 && code != 401 && code != 403 }
	if w = serve(srv, remoteRequest("GET", "/remote-pair.html", "")); !allowed(w.Code) {
		t.Fatal("pairing page gated behind sign-in", w.Code)
	}
	if w = serve(srv, remoteRequest("GET", "/remote-pair.js", "")); !allowed(w.Code) {
		t.Fatal("pairing script gated behind sign-in", w.Code)
	}
	nav := remoteRequest("GET", "/remote-pair.html", "")
	nav.Header.Set("Sec-Fetch-Site", "cross-site")
	nav.Header.Set("Sec-Fetch-Mode", "navigate")
	nav.Header.Set("Sec-Fetch-Dest", "document")
	nav.Header.Del("Origin")
	if w = serve(srv, nav); !allowed(w.Code) {
		t.Fatal("pairing link opened from another app was blocked", w.Code)
	}
	if w = serve(srv, remoteRequest("GET", "/index.html", "")); w.Code != 303 {
		t.Fatal("other pages must still require sign-in", w.Code)
	}
	for _, path := range []string{"/api/remote-access/pairing", "/api/remote-access/devices"} {
		if w = serve(srv, remoteRequest("GET", path, "")); w.Code != 403 {
			t.Fatal("pairing management reachable remotely", path, w.Code)
		}
	}
	plain := remoteRequest("POST", "/api/remote-access/pair", `{"credential":"`+offer.Code+`"}`)
	plain.Header.Set("X-Forwarded-Proto", "http")
	if w = serve(srv, plain); w.Code != 403 {
		t.Fatal("pairing accepted over cleartext", w.Code)
	}
	if w = serve(srv, remoteRequest("POST", "/api/remote-access/pair", `{"credential":"999999x","device_name":"guess"}`)); w.Code != 401 {
		t.Fatal("wrong code accepted", w.Code)
	}

	body, _ := json.Marshal(map[string]string{"credential": fragment.Get("code"), "device_name": "Pixel 9"})
	w = serve(srv, remoteRequest("POST", "/api/remote-access/pair", string(body)))
	var paired struct {
		Token    string `json:"token"`
		DeviceID string `json:"device_id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &paired) != nil || !strings.HasPrefix(paired.Token, "bt_") || paired.Token == m.View().Token || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("pairing failed", w.Code, w.Body.String())
	}
	if w = serve(srv, remoteRequest("POST", "/api/remote-access/pair", string(body))); w.Code != 401 {
		t.Fatal("pairing secret reusable")
	}
	w = serve(srv, local("GET", "/api/remote-access/pairing", nil))
	if !strings.Contains(w.Body.String(), paired.DeviceID) || strings.Contains(w.Body.String(), paired.Token) {
		t.Fatal("desktop not told which device paired, or Token leaked", w.Body.String())
	}

	cookie, _ := loginRemote(t, srv, paired.Token)
	r := remoteRequest("GET", "/api/status", "")
	r.AddCookie(cookie)
	if w = serve(srv, r); w.Code != 200 {
		t.Fatal("device session rejected", w.Code)
	}
	w = serve(srv, local("GET", "/api/remote-access/devices", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"Pixel 9"`) || strings.Contains(w.Body.String(), "token") {
		t.Fatal("device list wrong or exposes Token data", w.Body.String())
	}

	// Removing the device ends its open stream and future requests.
	w = serve(srv, local("POST", "/api/direct", strings.NewReader(`{"employee_id":"bot_leader"}`)))
	var direct struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(w.Body.Bytes(), &direct) != nil || direct.ID == "" {
		t.Fatal("missing project", w.Body.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream := remoteRequest("GET", "/api/events?project_id="+direct.ID, "").WithContext(ctx)
	stream.AddCookie(cookie)
	recorder := &streamRecorder{ResponseRecorder: httptest.NewRecorder(), ready: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { srv.ServeHTTP(recorder, stream); close(done) }()
	select {
	case <-recorder.ready:
	case <-ctx.Done():
		t.Fatal("stream did not open")
	}
	if w = serve(srv, local("DELETE", "/api/remote-access/devices/"+paired.DeviceID, nil)); w.Code != 200 || strings.Contains(w.Body.String(), paired.DeviceID) {
		t.Fatal("remove failed", w.Code, w.Body.String())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("removing the device did not disconnect its stream")
	}
	r = remoteRequest("GET", "/api/status", "")
	r.AddCookie(cookie)
	if w = serve(srv, r); w.Code != 401 {
		t.Fatal("removed device still authenticated", w.Code)
	}
	if w = serve(srv, local("DELETE", "/api/remote-access/devices/"+paired.DeviceID, nil)); w.Code != 404 {
		t.Fatal("second removal", w.Code)
	}
}

func lanRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, "http://192.168.1.5:8099"+path, strings.NewReader(body))
	r.RemoteAddr = "192.168.1.20:51234"
	r.Host = "192.168.1.5:8099"
	r.Header.Set("Origin", "http://192.168.1.5:8099")
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestRemoteLANDirectAccess(t *testing.T) {
	srv, m, local := remoteFixture(t)
	view := enableRemote(t, m)
	if w := serve(srv, local("POST", "/api/remote-access/pairing", nil)); w.Code != 409 || !strings.Contains(w.Body.String(), "LAN") {
		t.Fatal("LAN pairing before opt-in", w.Code, w.Body.String())
	}
	if w := serve(srv, lanRequest("GET", "/remote-pair.html", "")); w.Code != 403 {
		t.Fatal("cleartext LAN admitted before opt-in", w.Code)
	}
	raw, _ := json.Marshal(map[string]any{"revision": view.Revision, "lan_enabled": true, "enabled": true})
	if w := serve(srv, local("PUT", "/api/remote-access", bytes.NewReader(raw))); w.Code != 400 {
		t.Fatal("lan_enabled must be changed on its own", w.Code)
	}
	raw, _ = json.Marshal(map[string]any{"revision": view.Revision, "lan_enabled": true})
	if w := serve(srv, local("PUT", "/api/remote-access", bytes.NewReader(raw))); w.Code != 200 || !m.View().LANEnabled {
		t.Fatal("LAN opt-in failed", w.Code, w.Body.String())
	}
	// The real handler picks this machine's interface; a CI box may have none.
	if w := serve(srv, local("POST", "/api/remote-access/pairing", strings.NewReader(`{"route":"lan"}`))); w.Code == 200 {
		var offer struct{ Link, Route string }
		if json.Unmarshal(w.Body.Bytes(), &offer) != nil || offer.Route != "lan" || !strings.HasPrefix(offer.Link, "http://") || !strings.Contains(offer.Link, ":8099/remote-pair.html#") {
			t.Fatal("LAN pairing offer", w.Body.String())
		}
	} else if w.Code != 409 {
		t.Fatal("LAN pairing", w.Code, w.Body.String())
	}

	offer, err := m.OpenPairing("Mac", "http://192.168.1.5:8099")
	if err != nil {
		t.Fatal(err)
	}
	if w := serve(srv, lanRequest("GET", "/remote-pair.html", "")); w.Code == 303 || w.Code == 401 || w.Code == 403 {
		t.Fatal("LAN pairing page gated", w.Code)
	}
	for name, r := range map[string]*http.Request{
		"DNS Host (rebinding)": func() *http.Request { r := lanRequest("GET", "/api/status", ""); r.Host = "bots.local:8099"; return r }(),
		"cleartext via proxy": func() *http.Request {
			r := lanRequest("GET", "/api/status", "")
			r.Header.Set("X-Forwarded-Proto", "http")
			return r
		}(),
		"HTTPS Origin": func() *http.Request {
			r := lanRequest("GET", "/api/status", "")
			r.Header.Set("Origin", "https://192.168.1.5:8099")
			return r
		}(),
	} {
		if w := serve(srv, r); w.Code != 403 {
			t.Fatal(name, "admitted", w.Code)
		}
	}
	w := serve(srv, lanRequest("POST", "/api/remote-access/pair", `{"credential":"`+offer.Code+`","device_name":"Pixel"}`))
	var paired struct{ Token string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &paired) != nil || paired.Token == "" {
		t.Fatal("LAN pairing failed", w.Code, w.Body.String())
	}
	shared, _ := json.Marshal(map[string]string{"token": view.Token})
	if w = serve(srv, lanRequest("POST", "/api/remote-access/login", string(shared))); w.Code != 401 {
		t.Fatal("shared Token accepted over cleartext LAN", w.Code)
	}
	bearer := lanRequest("GET", "/api/status", "")
	bearer.Header.Set("Authorization", "Bearer "+view.Token)
	if w = serve(srv, bearer); w.Code != 401 {
		t.Fatal("shared Token bearer accepted over cleartext LAN", w.Code)
	}
	device, _ := json.Marshal(map[string]string{"token": paired.Token})
	w = serve(srv, lanRequest("POST", "/api/remote-access/login", string(device)))
	cookies := w.Result().Cookies()
	var login struct{ CSRF string }
	if w.Code != 200 || len(cookies) != 1 || cookies[0].Secure || !cookies[0].HttpOnly || json.Unmarshal(w.Body.Bytes(), &login) != nil {
		t.Fatal("LAN device login", w.Code, w.Body.String())
	}
	status := lanRequest("GET", "/api/status", "")
	status.AddCookie(cookies[0])
	if w = serve(srv, status); w.Code != 200 {
		t.Fatal("LAN session rejected", w.Code)
	}
	for _, path := range []string{"/api/providers", "/api/mcp", "/api/ssh/credentials/requests/x", "/api/ssh/connections", "/api/ssh/profiles"} {
		r := lanRequest("POST", path, `{}`)
		r.AddCookie(cookies[0])
		r.Header.Set("X-Botsteam-CSRF", login.CSRF)
		if w = serve(srv, r); w.Code != 403 || !strings.Contains(w.Body.String(), "secrets") {
			t.Fatal("secret entry allowed over cleartext LAN", path, w.Code, w.Body.String())
		}
	}

	httpsCookie, _ := loginRemote(t, srv, view.Token)
	w = serve(srv, local("POST", "/api/direct", strings.NewReader(`{"employee_id":"bot_leader"}`)))
	var direct struct{ ID string }
	if json.Unmarshal(w.Body.Bytes(), &direct) != nil || direct.ID == "" {
		t.Fatal("missing project", w.Body.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream := lanRequest("GET", "/api/events?project_id="+direct.ID, "").WithContext(ctx)
	stream.AddCookie(cookies[0])
	recorder := &streamRecorder{ResponseRecorder: httptest.NewRecorder(), ready: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { srv.ServeHTTP(recorder, stream); close(done) }()
	select {
	case <-recorder.ready:
	case <-ctx.Done():
		t.Fatal("LAN stream did not open")
	}
	raw, _ = json.Marshal(map[string]any{"revision": m.View().Revision, "lan_enabled": false})
	if w = serve(srv, local("PUT", "/api/remote-access", bytes.NewReader(raw))); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("turning LAN off did not end the LAN stream")
	}
	status = lanRequest("GET", "/api/status", "")
	status.AddCookie(cookies[0])
	if w = serve(srv, status); w.Code != 403 {
		t.Fatal("LAN request after opt-out", w.Code)
	}
	r := remoteRequest("GET", "/api/status", "")
	r.AddCookie(httpsCookie)
	if w = serve(srv, r); w.Code != 200 {
		t.Fatal("turning LAN off revoked HTTPS sessions", w.Code)
	}
}
