package workbuddy

import (
	"context"
	"errors"
	"slices"
	"time"
)

func (s *store) refresh(ctx context.Context, a account) (account, error) {
	h := map[string]string{"X-Refresh-Token": a.Refresh}
	if a.Enterprise != "" {
		h["X-Enterprise-Id"] = a.Enterprise
	}
	var t tokenData
	if e := s.request(ctx, "POST", "/v2/plugin/auth/token/refresh", nil, h, &t); e != nil {
		return account{}, e
	}
	c, expiry, e := t.metadata()
	if e != nil {
		return account{}, e
	}
	uid, tenant := first(c.UserID, c.UID, c.Sub), first(c.EnterpriseID, t.EnterpriseID)
	if uid != "" && a.UID != "" && uid != a.UID || tenant != "" && a.Enterprise != "" && tenant != a.Enterprise {
		return account{}, errChanged
	}
	if expiry <= time.Now().Unix() {
		return account{}, errors.New("workbuddy: refreshed token has no valid expiry")
	}
	a.Access = t.AccessToken
	a.Expires = expiry
	if t.RefreshToken != "" {
		a.Refresh = t.RefreshToken
	}
	return a, nil
}

// Single flight per store/account, including rejected refreshes. Don't hold
// the disk lock during IO; verify an in-flight refresh can't undo logout.
func (s *store) fresh(ctx context.Context, id string) (account, error) {
	if e := ctx.Err(); e != nil {
		return account{}, e
	}
	s.Lock()
	d, e := s.load()
	if e != nil {
		s.Unlock()
		return account{}, e
	}
	ptr := d.find(id)
	if ptr == nil {
		s.Unlock()
		return account{}, errAccount
	}
	a := *ptr
	now := time.Now().Unix()
	if a.Expires > now+60 || a.Refresh == "" && a.Expires > now {
		s.Unlock()
		return a, nil
	}
	if a.Refresh == "" {
		s.Unlock()
		return account{}, errors.New("workbuddy: account expired; sign in again")
	}
	if f := s.flights[id]; f != nil {
		s.Unlock()
		select {
		case <-ctx.Done():
			return account{}, ctx.Err()
		case <-f.done:
			return f.a, f.err
		}
	}
	f := &flight{done: make(chan struct{})}
	s.flights[id] = f
	s.Unlock()
	updated, e := s.refresh(ctx, a)
	s.Lock()
	defer s.Unlock()
	if e == nil {
		d, e = s.load()
		if e == nil {
			cur := d.find(id)
			if cur == nil || cur.Access != a.Access || cur.Refresh != a.Refresh {
				e = errChanged
			} else {
				cur.Access, cur.Refresh, cur.Expires = updated.Access, updated.Refresh, updated.Expires
				e = s.save(d)
				if e == nil {
					f.a = *cur
				}
			}
		}
	}
	f.err = e
	delete(s.flights, id)
	close(f.done)
	return f.a, e
}

var errModel = errors.New("workbuddy: model unavailable in eligible account catalog")

func (a account) offers(model string) bool {
	return slices.ContainsFunc(a.Models, func(m Model) bool { return m.ID == model })
}
func (s *store) choose(model string, advance bool) (string, error) {
	s.Lock()
	defer s.Unlock()
	d, e := s.load()
	if e != nil {
		return "", e
	}
	active := d.find(d.Active)
	if active == nil {
		return "", errAccount
	}
	if !d.Rotate {
		if !active.offers(model) {
			return "", errModel
		}
		return d.Active, nil
	}
	var ids []string
	for _, a := range d.Accounts {
		if a.offers(model) {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return "", errModel
	}
	i := slices.Index(ids, d.Last[model])
	if i < 0 {
		i = max(0, slices.Index(ids, d.Active))
	} else if advance {
		i = (i + 1) % len(ids)
	}
	if advance && d.Last[model] != ids[i] {
		if d.Last == nil {
			d.Last = map[string]string{}
		}
		d.Last[model] = ids[i]
		if e = s.save(d); e != nil {
			return "", e
		}
	}
	return ids[i], nil
}

// Resolve reserves one account for a run. advance=false does not consume a
// turn; with rotation on it reuses the last reservation for that model. Keep
// the returned configuration for the entire run; do not resolve on rejection.
func Resolve(ctx context.Context, dir, region, model string, advance bool) (Credential, error) {
	s, e := get(dir, region)
	if e != nil {
		return Credential{}, e
	}
	if e = ctx.Err(); e != nil {
		return Credential{}, e
	}
	id, e := s.choose(model, advance)
	if e != nil {
		return Credential{}, e
	}
	a, e := s.fresh(ctx, id)
	if e != nil {
		return Credential{}, e
	}
	if !a.offers(model) {
		return Credential{}, errModel
	}
	h := map[string]string{"User-Agent": userAgent, "X-Conversation-ID": opaqueID(), "X-Conversation-Request-ID": opaqueID(), "X-Conversation-Message-ID": opaqueID()}
	if a.UID != "" {
		h["X-User-Id"] = a.UID
	} else {
		h["X-No-User-Id"] = "1"
	}
	if a.Enterprise != "" {
		h["X-Enterprise-Id"] = a.Enterprise
	} else {
		h["X-No-Enterprise-Id"] = "1"
	}
	if region == "cn" {
		h["X-Domain"] = "www.codebuddy.cn"
	} else {
		h["X-Domain"] = "www.workbuddy.ai"
	}
	return Credential{BaseURL: s.base() + "/v2", AccessToken: a.Access, Headers: h, store: s, accountID: id, expires: a.Expires}, nil
}

// Token refreshes proactively on long-running tool loops, without selecting a
// different account or replaying a rejected request. An open stream is untouched.
func (c Credential) Token(ctx context.Context) (string, error) {
	if c.store == nil || c.expires > time.Now().Unix()+60 {
		return c.AccessToken, nil
	}
	a, err := c.store.fresh(ctx, c.accountID)
	if err != nil {
		return "", err
	}
	return a.Access, nil
}
