package workbuddy

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

var freeRate = regexp.MustCompile(`^x?0(\.0+)?(\s+(?i:credits?))?$`)

type wireCatalog struct {
	Agents []struct {
		Name   string
		Models []string
	}
	Models []struct {
		ID, Name                                   string
		Credits                                    json.RawMessage
		Disabled, SupportsReasoning, OnlyReasoning bool
		MaxInputTokens, MaxOutputTokens            int
	}
}

func (w wireCatalog) eligibleModels(includePaid bool) ([]Model, error) {
	if w.Models == nil {
		return nil, errResponse
	}
	byID := map[string]Model{}
	for _, m := range w.Models {
		var credits string
		_ = json.Unmarshal(m.Credits, &credits)
		if !label(credits) {
			credits = ""
		}
		if !visible(m.ID, 256) || m.Disabled || m.MaxInputTokens <= 0 || m.MaxOutputTokens <= 0 || (!includePaid && !freeRate.MatchString(strings.TrimSpace(credits))) {
			continue
		}
		name := m.Name
		if !label(name) {
			name = m.ID
		}
		byID[m.ID] = Model{ID: m.ID, Name: name, ContextWindow: m.MaxInputTokens, MaxTokens: m.MaxOutputTokens, Reasoning: m.SupportsReasoning || m.OnlyReasoning, Credits: credits}
	}
	for _, a := range w.Agents {
		if a.Name != "cli" {
			continue
		}
		out := []Model{}
		for _, id := range a.Models {
			if m, ok := byID[id]; ok {
				out = append(out, m)
				delete(byID, id)
			}
		}
		return out, nil
	}
	return nil, errors.New("workbuddy: missing agent roster in catalog")
}
func (s *store) fetch(ctx context.Context, a account, includePaid bool) ([]Model, error) {
	var w wireCatalog
	h := map[string]string{"Authorization": "Bearer " + a.Access}
	e := s.request(ctx, "GET", "/v3/config", nil, h, &w)
	if e == httpStatus(404) || e == httpStatus(410) {
		path := "/v2/enterprises/personal/models"
		if s.region == "cn" {
			path = "/console/enterprises/personal/models"
		}
		e = s.request(ctx, "GET", path, nil, h, &w)
	}
	if e != nil {
		return nil, e
	}
	return w.eligibleModels(includePaid)
}

// Catalog refreshes the active account, or each account when rotating. It
// doesn't probe chat entitlement or retry another account on rejection.
func Catalog(ctx context.Context, dir, region string, includePaid bool) ([]Model, error) {
	s, e := get(dir, region)
	if e != nil {
		return nil, e
	}
	s.Lock()
	d, e := s.load()
	s.Unlock()
	if e != nil {
		return nil, e
	}
	if d.find(d.Active) == nil {
		return nil, errAccount
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for _, entry := range d.Accounts {
		if !d.Rotate && entry.ID != d.Active {
			continue
		}
		a, e := s.fresh(ctx, entry.ID)
		if e != nil {
			return nil, e
		}
		rows, e := s.fetch(ctx, a, includePaid)
		if e != nil {
			return nil, e
		}
		e = mutate(dir, region, func(doc *document) error {
			cur := doc.find(a.ID)
			if cur == nil || cur.Access != a.Access {
				return errChanged
			}
			cur.Models = rows
			return nil
		})
		if e != nil {
			return nil, e
		}
	}
	return Models(dir, region)
}
