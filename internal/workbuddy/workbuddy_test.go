package workbuddy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func mock(t *testing.T, f transport) {
	t.Helper()
	old := client
	copy := *old
	copy.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "www.workbuddy.ai" && r.URL.Host != "copilot.tencent.com" || r.UserAgent() != userAgent || r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" {
			t.Error("unexpected request destination or identity")
		}
		return f(r)
	})
	client = &copy
	t.Cleanup(func() { client = old })
}
func response(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}
func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func seed(t *testing.T, dir string, ids ...string) {
	t.Helper()
	check(t, mutate(dir, "cn", func(d *document) error {
		d.Active = ids[0]
		for _, id := range ids {
			d.Accounts = append(d.Accounts, account{Account: Account{id, id}, UID: id, Access: "access-" + id, Refresh: "refresh-" + id, Expires: time.Now().Add(time.Hour).Unix(), Models: []Model{{ID: "shared"}}})
		}
		return nil
	}))
}
func TestLoginCatalogAndPrivateViews(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	ctx := t.Context()
	polls := 0
	token := "head." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"user","nickname":"Alice"}`)) + ".sig"
	mock(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "www.workbuddy.ai" || r.Header.Get("X-Refresh-Token") != "" {
			t.Error("wrong region or credential")
		}
		switch r.URL.Path {
		case "/v2/plugin/auth/state":
			if r.Method != "POST" || len(r.URL.Query().Get("nonce")) != 32 {
				t.Error("invalid start request")
			}
			return response(200, `{"code":0,"data":{"state":"st","authUrl":"https://www.workbuddy.ai/login/?platform=CLI&state=st"}}`)
		case "/v2/plugin/auth/token":
			if r.URL.Query().Get("state") != "st" || r.Header.Get("Authorization") != "" {
				t.Error("poll request")
			}
			polls++
			if polls == 1 {
				return response(400, `{"code":11217}`)
			}
			return response(200, fmt.Sprintf(`{"code":0,"data":{"accessToken":%q,"expiresIn":3600,"refreshToken":"private-refresh"}}`, token))
		case "/v3/config":
			if r.Header.Get("Authorization") != "Bearer "+token {
				t.Error("wrong account")
			}
			return response(200, `{"code":0,"data":{"agents":[{"name":"cli","models":["ok","paid","unknown","disabled","ok"]}],"models":[{"id":"ok","name":"Reasoner","maxInputTokens":9000,"maxOutputTokens":1000,"supportsReasoning":true,"credits":"x0.00 credits"},{"id":"paid","maxInputTokens":9000,"maxOutputTokens":1000,"credits":"x1"},{"id":"unknown","maxInputTokens":9000,"maxOutputTokens":1000},{"id":"disabled","maxInputTokens":9000,"maxOutputTokens":1000,"credits":"0","disabled":true},{"id":"outside-roster","maxInputTokens":9000,"maxOutputTokens":1000,"credits":"0"}]}}`)
		default:
			return nil, errors.New("unexpected path")
		}
	})
	url, e := Start(ctx, dir, "global")
	check(t, e)
	if !strings.HasPrefix(url, "https://www.workbuddy.ai/login/") {
		t.Fatal("browser URL")
	}
	v, e := State(dir, "global")
	check(t, e)
	if !v.Pending {
		t.Fatal("missing pending login")
	}
	done, e := Poll(ctx, dir, "global")
	check(t, e)
	if done {
		t.Fatal("premature completion")
	}
	done, e = Poll(ctx, dir, "global")
	check(t, e)
	if !done {
		t.Fatal("login not saved")
	}
	v, e = State(dir, "global")
	check(t, e)
	view, e := json.Marshal(v)
	check(t, e)
	if v.Pending || len(v.Accounts) != 1 || v.Active != v.Accounts[0].ID || v.Accounts[0].Name != "Alice" || strings.Contains(string(view), "private-refresh") || strings.Contains(string(view), token) {
		t.Fatal("invalid public state")
	}
	if _, e = Resolve(ctx, dir, "global", "ok", true); !errors.Is(e, errModel) {
		t.Fatal("uncatalogued model allowed")
	}
	rows, e := Catalog(ctx, dir, "global", false)
	check(t, e)
	cached, e := Models(dir, "global")
	check(t, e)
	if !slices.Equal(rows, []Model{{"ok", "Reasoner", 9000, 1000, true, "x0.00 credits"}}) || !slices.Equal(rows, cached) {
		t.Fatal("invalid catalog")
	}
	all, e := Catalog(ctx, dir, "global", true)
	check(t, e)
	if len(all) != 3 || all[1].ID != "paid" || all[1].Credits != "x1" {
		t.Fatal("explicit paid catalog scope")
	}
	cred, e := Resolve(ctx, dir, "global", "ok", true)
	check(t, e)
	if cred.BaseURL != "https://www.workbuddy.ai/v2" || cred.AccessToken != token || cred.Headers["User-Agent"] != userAgent || cred.Headers["X-Refresh-Token"] != "" {
		t.Fatal("incorrect run config")
	}
	for path, want := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, "global.json"): 0600} {
		info, e := os.Stat(path)
		check(t, e)
		if runtime.GOOS != "windows" && info.Mode().Perm() != want {
			t.Error("permissions", info.Mode().Perm())
		}
	}
	cn, e := State(dir, "cn")
	check(t, e)
	if len(cn.Accounts) != 0 {
		t.Fatal("region leak")
	}
}
func TestBrowserValidationAndCancellation(t *testing.T) {
	for _, url := range []string{"http://www.workbuddy.ai/login?state=s", "https://www.workbuddy.ai.evil/login?state=s", "https://www.workbuddy.ai:443/login?state=s", "https://other@www.workbuddy.ai/login?state=s", "https://www.workbuddy.ai/login?state=wrong", "https://www.workbuddy.ai/go?state=s", "https://www.workbuddy.ai/login?state=s&state=evil", "https://www.codebuddy.cn/login?state=s"} {
		if validBrowser("global", "s", url) {
			t.Fatalf("accepted %q", url)
		}
	}
	dir := t.TempDir()
	started := make(chan struct{})
	release := make(chan struct{})
	mock(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v2/plugin/auth/state" {
			return response(200, `{"code":0,"data":{"authUrl":"https://www.codebuddy.cn/login?state=s","state":"s"}}`)
		}
		close(started)
		<-release
		return response(200, `{"code":0,"data":{"accessToken":"private","expiresIn":3600}}`)
	})
	_, e := Start(t.Context(), dir, "cn")
	check(t, e)
	done := make(chan error)
	go func() { _, e := Poll(t.Context(), dir, "cn"); done <- e }()
	<-started
	Cancel(dir, "cn")
	close(release)
	if !errors.Is(<-done, errLogin) {
		t.Fatal("canceled poll saved")
	}
	v, e := State(dir, "cn")
	check(t, e)
	if v.Pending || len(v.Accounts) > 0 {
		t.Fatal("canceled login revived")
	}
	if _, e := State(dir, "../bad"); e == nil {
		t.Fatal("invalid region accepted")
	}
}
func TestRotationAndCatalogScope(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir, "a", "b")
	mock(t, func(r *http.Request) (*http.Response, error) {
		acct := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer access-")
		if acct != "a" && acct != "b" {
			return nil, errors.New("wrong credential")
		}
		if r.URL.Path == "/v3/config" {
			return response(404, "")
		}
		if r.URL.Path != "/console/enterprises/personal/models" {
			return nil, errors.New("wrong fallback")
		}
		return response(200, fmt.Sprintf(`{"code":0,"data":{"agents":[{"name":"cli","models":["shared",%q]}],"models":[{"id":"shared","credits":"0","maxInputTokens":10,"maxOutputTokens":1},{"id":%q,"credits":"x0","maxInputTokens":10,"maxOutputTokens":1}]}}`, acct, acct))
	})
	ctx := t.Context()
	resolve := func(model string, advance bool, want string) {
		t.Helper()
		c, e := Resolve(ctx, dir, "cn", model, advance)
		check(t, e)
		if c.AccessToken != "access-"+want {
			t.Error("wrong selected account", model, want)
		}
	}
	check(t, Rotation(dir, "cn", true))
	rows, e := Catalog(ctx, dir, "cn", false)
	check(t, e)
	if len(rows) != 3 {
		t.Fatal("rotating catalog not union")
	}
	resolve("shared", true, "a")
	resolve("shared", false, "a")
	resolve("shared", true, "b")
	resolve("shared", true, "a")
	resolve("b", true, "b")
	resolve("b", true, "b")
	check(t, Rotation(dir, "cn", false))
	rows, e = Models(dir, "cn")
	check(t, e)
	if len(rows) != 2 {
		t.Fatal("inactive models shown")
	}
	if _, e = Resolve(ctx, dir, "cn", "b", true); !errors.Is(e, errModel) {
		t.Fatal("used inactive account")
	}
	check(t, Select(dir, "cn", "b"))
	resolve("shared", true, "b")
	check(t, Remove(dir, "cn", "b"))
	resolve("shared", true, "a")
	if e = Select(dir, "cn", "b"); e == nil {
		t.Fatal("selected removed account")
	}
}
func TestRefreshSingleFlightAndNoFailover(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir, "a", "b")
	expire := func() { check(t, mutate(dir, "cn", func(d *document) error { d.Accounts[0].Expires = 0; return nil })) }
	expire()
	var calls atomic.Int32
	var reject atomic.Bool
	mock(t, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Path != "/v2/plugin/auth/token/refresh" || r.Method != "POST" || r.Header.Get("Authorization") != "" {
			t.Error("wrong refresh request")
		}
		if reject.Load() {
			if r.Header.Get("X-Refresh-Token") != "rotated" {
				t.Error("wrong rotated token")
			}
			return response(401, "private token rejected")
		}
		if r.Header.Get("X-Refresh-Token") != "refresh-a" {
			t.Error("wrong account refreshed")
		}
		return response(200, `{"code":0,"data":{"accessToken":"new-access","refreshToken":"rotated","expiresIn":3600}}`)
	})
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := Resolve(t.Context(), dir, "cn", "shared", false)
			if e != nil || c.AccessToken != "new-access" {
				t.Error("did not receive refreshed token")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("refresh count", calls.Load())
	}
	expire()
	reject.Store(true)
	check(t, Rotation(dir, "cn", true))
	c, e := Resolve(t.Context(), dir, "cn", "shared", true)
	if e == nil || c.AccessToken != "" || strings.Contains(e.Error(), "private token") || calls.Load() != 2 {
		t.Fatal("failed refresh not propagated safely")
	}
}
func TestUpstreamBoundaries(t *testing.T) {
	for _, kind := range []string{"redirect", "oversize", "transport", "body", "missing-code"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			mock(t, func(r *http.Request) (*http.Response, error) {
				calls++
				switch kind {
				case "redirect":
					res, _ := response(307, "")
					res.Header.Set("Location", "https://not-allowed.test/private")
					return res, nil
				case "oversize":
					return response(200, strings.Repeat(" ", maxResponse+1))
				case "transport":
					return nil, errors.New("SECRET")
				case "body":
					return response(401, "SECRET")
				default:
					return response(200, `{"msg":"SECRET","data":{"state":"s","authUrl":"https://www.workbuddy.ai/login?state=s"}}`)
				}
			})
			if _, e := Start(context.Background(), t.TempDir(), "global"); e == nil || strings.Contains(e.Error(), "SECRET") || calls != 1 {
				t.Fatal("unsafe upstream handling")
			}
		})
	}
}

func TestRemoveDuringRefresh(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir, "a")
	check(t, mutate(dir, "cn", func(d *document) error { d.Accounts[0].Expires = 0; return nil }))
	entered, release := make(chan struct{}), make(chan struct{})
	mock(t, func(*http.Request) (*http.Response, error) {
		close(entered)
		<-release
		return response(200, `{"code":0,"data":{"accessToken":"new-access","expiresIn":3600}}`)
	})
	done := make(chan error, 1)
	go func() { _, err := Resolve(t.Context(), dir, "cn", "shared", true); done <- err }()
	<-entered
	err := Remove(dir, "cn", "a")
	close(release)
	check(t, err)
	if !errors.Is(<-done, errChanged) {
		t.Fatal("removed account resolved")
	}
	v, err := State(dir, "cn")
	check(t, err)
	if len(v.Accounts) != 0 {
		t.Fatal("pending refresh restored removed account")
	}
}

func TestUnsafeExistingStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions and symbolic links")
	}
	dir := t.TempDir()
	seed(t, dir, "a")
	path := filepath.Join(dir, "cn.json")
	check(t, os.Chmod(path, 0644))
	if _, err := State(dir, "cn"); !errors.Is(err, errStore) {
		t.Fatal("read non-private store")
	}
	check(t, os.Rename(path, path+".moved"))
	check(t, os.Symlink(path+".moved", path))
	if err := Remove(dir, "cn", "a"); !errors.Is(err, errStore) {
		t.Fatal("used a symlinked store")
	}
}
