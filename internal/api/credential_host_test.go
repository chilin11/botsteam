package api_test

import (
	"botsteam/internal/api"
	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCredentialHostRejectsUIRunAndLANIdentities(t *testing.T) {
	f := newBrowserFixture(t)
	for _, endpoint := range []string{"/api/credential-host/poll", "/api/credential-host/result"} {
		method := "GET"
		if strings.HasSuffix(endpoint, "result") {
			method = "POST"
		}
		for _, token := range []string{"", f.token, f.srv.LoginToken()} {
			if w := f.request(context.Background(), method, endpoint, token, `{}`); w.Code != 401 {
				t.Fatalf("%s token accepted: %d", endpoint, w.Code)
			}
		}
		req := f.ui(method, endpoint, strings.NewReader(`{}`))
		w := httptest.NewRecorder()
		f.srv.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatalf("UI cookie accepted: %d", w.Code)
		}
		req = f.ui(method, endpoint, strings.NewReader(`{}`))
		req.RemoteAddr = "192.168.1.2:12345"
		req.Header.Set("Authorization", "Bearer "+browserHostToken)
		w = httptest.NewRecorder()
		f.srv.ServeHTTP(w, req)
		if w.Code < 400 {
			t.Fatal("LAN host token accepted")
		}
	}
}
func TestCredentialHostOneShotResultAndDedicatedInput(t *testing.T) {
	f := newBrowserFixture(t)
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	os.Chmod(dir, 0700)
	vault := credentialhost.New()
	remote, err := api.NewRemoteService(remotessh.Options{TrustFile: filepath.Join(dir, "known_hosts"), Credentials: vault})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Manager.Close()
	f.srv.ConfigureServices(api.Services{Browser: f.host, Permissions: f.broker, Remote: remote})
	scope := credentialhost.Scope{Host: "fixture.test", Port: 22, User: "fixture", HostKey: "SHA256:fixture", Kind: "sudo-password"}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	online, stop := context.WithCancel(ctx)
	stop()
	vault.Poll(online)
	poll := make(chan *httptest.ResponseRecorder, 1)
	go func() { poll <- f.request(ctx, "GET", "/api/credential-host/poll", browserHostToken, "") }()
	done := make(chan string, 1)
	go func() { done <- vault.Put(ctx, scope, "fixture-credential-never-event") }()
	w := <-poll
	if w.Code != 200 {
		t.Fatalf("poll %d %s", w.Code, w.Body.String())
	}
	var command credentialhost.Command
	json.Unmarshal(w.Body.Bytes(), &command)
	if command.Secret != "fixture-credential-never-event" || command.Action != "set" {
		t.Fatal("missing private command")
	}
	reply, _ := json.Marshal(credentialhost.Result{ID: command.ID, OK: true})
	if w = f.request(ctx, "POST", "/api/credential-host/result", browserHostToken, string(reply)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if state := <-done; state != "saved" {
		t.Fatal(state)
	}
	if w = f.request(ctx, "POST", "/api/credential-host/result", browserHostToken, string(reply)); w.Code != 409 {
		t.Fatal("duplicate accepted")
	}
	answer := make(chan string, 1)
	go func() {
		v, _ := vault.Ask(ctx, credentialhost.Prompt{Scope: scope, RunID: "run", TaskID: "task", Command: "fixture command"})
		answer <- v
	}()
	var pending []credentialhost.Prompt
	for i := 0; i < 100; i++ {
		pending = vault.Pending()
		if len(pending) > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	w = httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("GET", "/api/ssh/credentials/pending", nil))
	if strings.Contains(w.Body.String(), "fixture-credential-never-event") || w.Code != 200 {
		t.Fatal("secret in UI pending")
	}
	raw := `{"secret":"fixture-answer","cancel":false}`
	w = httptest.NewRecorder()
	f.srv.ServeHTTP(w, f.ui("POST", "/api/ssh/credentials/requests/"+pending[0].ID, strings.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if v := <-answer; v != "fixture-answer" {
		t.Fatal("answer not delivered")
	}
	if len(vault.Pending()) != 0 {
		t.Fatal("answer persisted in inbox")
	}
}
