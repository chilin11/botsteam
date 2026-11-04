package api_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"botsteam/internal/remoteaccess"
)

func TestRemoteConnectionAddressIsLocalOnlyAndRevisionFenced(t *testing.T) {
	srv, m, local := remoteFixture(t)
	before := enableRemote(t, m)
	cookie, _ := loginRemote(t, srv, before.Token)
	body := fmt.Sprintf(`{"revision":%d,"public_url":"https://BOTS.example.com:443/"}`, before.Revision)
	w := serve(srv, local("PUT", "/api/remote-access", strings.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("save address: %d %s", w.Code, w.Body.String())
	}
	var after remoteaccess.Config
	if json.Unmarshal(w.Body.Bytes(), &after) != nil || after.PublicURL != "https://bots.example.com" || after.Token != before.Token || !after.Enabled {
		t.Fatal("bad address response")
	}
	r := remoteRequest("GET", "/api/status", "")
	r.AddCookie(cookie)
	if w = serve(srv, r); w.Code != 200 {
		t.Fatal("address save revoked remote cookie", w.Code)
	}
	if w = serve(srv, remoteRequest("GET", "/api/remote-access", "")); w.Code != 403 {
		t.Fatal("remote caller read local connection details")
	}
	if w = serve(srv, local("PUT", "/api/remote-access", strings.NewReader(body))); w.Code != 409 {
		t.Fatal("stale address save accepted")
	}
	bad := fmt.Sprintf(`{"revision":%d,"public_url":"https://secret@bots.example.com"}`, after.Revision)
	w = serve(srv, local("PUT", "/api/remote-access", strings.NewReader(bad)))
	if w.Code != 400 || strings.Contains(w.Body.String(), "secret") || m.View() != after {
		t.Fatal("invalid address changed state or leaked input")
	}
}
