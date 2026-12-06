package workbuddy

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

var errLogin = errors.New("workbuddy: no current browser login")

func validBrowser(region, state, raw string) bool {
	if !visible(state, 2048) || !visible(raw, 8192) || strings.Contains(raw, `\`) {
		return false
	}
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	allowed := region == "global" && u.Host == "www.workbuddy.ai" || region == "cn" && (u.Host == "www.codebuddy.cn" || u.Host == "copilot.tencent.com")
	if !allowed || strings.TrimSuffix(u.EscapedPath(), "/") != "/login" {
		return false
	}
	q, e := url.ParseQuery(u.RawQuery)
	return e == nil && len(q["state"]) == 1 && q.Get("state") == state
}
func Start(ctx context.Context, dir, region string) (string, error) {
	s, e := get(dir, region)
	if e != nil {
		return "", e
	}
	p := &login{until: time.Now().Add(15 * time.Minute)}
	s.Lock()
	s.pending = p
	s.Unlock()
	var data struct{ State, AuthURL string }
	e = s.request(ctx, "POST", "/v2/plugin/auth/state", url.Values{"platform": {"CLI"}, "nonce": {opaqueID()}}, nil, &data)
	s.Lock()
	defer s.Unlock()
	if s.currentLogin() != p {
		return "", errLogin
	}
	if e == nil && !validBrowser(region, data.State, data.AuthURL) {
		e = errResponse
	}
	if e != nil {
		s.pending = nil
		return "", e
	}
	p.state = data.State
	return data.AuthURL, nil
}
func Cancel(dir, region string) {
	if s, e := get(dir, region); e == nil {
		s.Lock()
		s.pending = nil
		s.Unlock()
	}
}

type tokenData struct {
	AccessToken, RefreshToken, Nickname, EnterpriseID string
	ExpiresIn                                         int64
}
type claims struct {
	UserID, UID, Sub, EnterpriseID, Nickname, Name string
	Exp                                            int64
}

// The HTTPS token endpoint is the authority. JWT fields are display/routing
// metadata only; they never choose hosts or authorize local operations.
func (t tokenData) metadata() (c claims, expiry int64, err error) {
	if !visible(t.AccessToken, 32768) || t.RefreshToken != "" && !visible(t.RefreshToken, 32768) {
		return c, 0, errResponse
	}
	parts := strings.Split(t.AccessToken, ".")
	if len(parts) == 3 {
		if b, e := base64.RawURLEncoding.DecodeString(parts[1]); e == nil {
			var v claims
			if json.Unmarshal(b, &v) == nil {
				c = v
			}
		}
	}
	expiry = c.Exp
	if t.ExpiresIn > 0 && t.ExpiresIn <= 10*365*24*3600 {
		relative := time.Now().Unix() + t.ExpiresIn
		if expiry <= 0 || relative < expiry {
			expiry = relative
		}
	}
	return c, expiry, nil
}
func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
func (t tokenData) account() (account, error) {
	c, expiry, e := t.metadata()
	if e != nil {
		return account{}, e
	}
	uid, tenant := first(c.UserID, c.UID, c.Sub), first(c.EnterpriseID, t.EnterpriseID)
	if uid != "" && !visible(uid, 512) || tenant != "" && !visible(tenant, 512) {
		return account{}, errResponse
	}
	id := opaqueID()
	if uid != "" {
		hash := sha256.Sum256([]byte(tenant + "\x00" + uid))
		id = hex.EncodeToString(hash[:16])
	}
	name := first(c.Nickname, c.Name, t.Nickname)
	if !label(name) {
		name = "WorkBuddy " + id[:8]
	}
	return account{Account: Account{id, name}, UID: uid, Enterprise: tenant, Access: t.AccessToken, Refresh: t.RefreshToken, Expires: expiry}, nil
}
func Poll(ctx context.Context, dir, region string) (bool, error) {
	s, e := get(dir, region)
	if e != nil {
		return false, e
	}
	s.Lock()
	p := s.currentLogin()
	if p == nil {
		s.Unlock()
		return false, errLogin
	}
	if p.state == "" || p.polling {
		s.Unlock()
		return false, nil
	}
	p.polling = true
	state := p.state
	s.Unlock()
	var t tokenData
	e = s.request(ctx, "GET", "/v2/plugin/auth/token", url.Values{"state": {state}}, nil, &t)
	s.Lock()
	defer s.Unlock()
	p.polling = false
	if s.currentLogin() != p {
		return false, errLogin
	}
	if errors.Is(e, errWaiting) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	s.pending = nil
	a, e := t.account()
	if e != nil {
		return false, e
	}
	d, e := s.load()
	if e != nil {
		return false, e
	}
	if old := d.find(a.ID); old != nil {
		*old = a
	} else {
		d.Accounts = append(d.Accounts, a)
	}
	d.Active = a.ID
	d.Last = nil
	if e = s.save(d); e != nil {
		return false, e
	}
	return true, nil
}
