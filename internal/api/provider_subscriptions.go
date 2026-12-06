package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// Subscription sign-in (Settings → Providers → "Sign in with a subscription").
// The bundled Pi runs each provider's own OAuth flow; BotsTeam only relays
// the steps (URL, device code, prompts) and stores which models to enable.

type providerView struct {
	ID         string                `json:"id"`
	Kind       string                `json:"kind,omitempty"` // "subscription" for OAuth sign-ins
	API        string                `json:"api"`
	BaseURL    string                `json:"baseUrl"`
	APIKey     string                `json:"apiKey"`
	Models     []piruntime.ModelSpec `json:"models"`
	AuthHeader *bool                 `json:"authHeader,omitempty"`
}

// One sign-in per agent directory at a time: two flows would race for the
// same loopback callback port. Finished sessions stay readable until the next
// sign-in starts so the UI can read their final state.
var subscriptionLogins = struct {
	sync.Mutex
	byID map[string]*piruntime.OAuthLogin
}{byID: map[string]*piruntime.OAuthLogin{}}

func (s *Server) registerSubscriptionRoutes() {
	s.mux.HandleFunc("GET /api/workbuddy/{region}", s.workBuddySettings)
	s.mux.HandleFunc("POST /api/workbuddy/{region}/{action}", s.workBuddySettings)
	s.mux.HandleFunc("GET /api/subscriptions", s.handleListSubscriptions)
	s.mux.HandleFunc("POST /api/subscriptions/{id}/login", s.handleStartSubscriptionLogin)
	s.mux.HandleFunc("GET /api/subscriptions/{id}/catalog", s.handleSubscriptionCatalog)
	s.mux.HandleFunc("POST /api/subscriptions/{id}/models", s.handleSaveSubscriptionModels)
	s.mux.HandleFunc("POST /api/subscriptions/{id}/logout", s.handleSubscriptionLogout)
	s.mux.HandleFunc("GET /api/subscription-logins/{login}", s.handleSubscriptionLoginState)
	s.mux.HandleFunc("POST /api/subscription-logins/{login}/input", s.handleSubscriptionLoginInput)
	s.mux.HandleFunc("POST /api/subscription-logins/{login}/cancel", s.handleSubscriptionLoginCancel)
}

func (s *Server) handleListProviders(w http.ResponseWriter, r *http.Request) {
	dir := s.agentDir()
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	piruntime.ApplyCatalogDefaults(&mf)
	views := make([]providerView, 0, len(mf.Providers))
	for id, p := range mf.Providers {
		maskedKey := ""
		if p.APIKey != "" {
			maskedKey = "••••••••"
		}
		views = append(views, providerView{ID: id, API: p.API, BaseURL: p.BaseURL, APIKey: maskedKey, Models: p.Models, AuthHeader: p.AuthHeader})
	}
	enabled, _ := piruntime.SubscriptionModels(dir)
	for id := range piruntime.SubscriptionAccounts(dir) {
		if _, shadowed := mf.Providers[id]; shadowed {
			continue
		}
		models := enabled[id]
		if models == nil {
			models = []piruntime.ModelSpec{}
		}
		views = append(views, providerView{ID: id, Kind: "subscription", Models: models})
	}
	views = s.appendWorkBuddyProviders(views, mf, enabled)
	if view, ok := s.antigravityProviderView(); ok {
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	writeJSON(w, http.StatusOK, views)
}

// A models.json provider must not take a subscription ID that is signed in or
// signing in: Pi prefers the stored OAuth credential and would send it to that
// base URL. The body is parsed exactly as handleSaveProvider decodes it (one
// JSON object, nothing after it), and the check and save share the registry
// lock with sign-in start so neither can slip between the other's steps.
func (s *Server) guardSubscriptionProviderID(next http.HandlerFunc) http.HandlerFunc {
	const limit = 8 << 20
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || len(body) > limit {
			writeError(w, http.StatusBadRequest, "invalid provider request")
			return
		}
		var req struct {
			ID string `json:"id"`
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid provider request")
			return
		}
		id, dir := strings.TrimSpace(req.ID), s.agentDir()
		subscriptionLogins.Lock()
		defer subscriptionLogins.Unlock()
		inUse := piruntime.SubscriptionAccounts(dir)[id]
		for _, l := range subscriptionLogins.byID {
			inUse = inUse || (l.AgentDir() == dir && l.Provider() == id && l.Running())
		}
		if inUse {
			writeError(w, http.StatusConflict, "provider id "+id+" is used by a subscription sign-in; choose another id")
			return
		}
		if piruntime.WorkBuddyRegion(id) != "" {
			writeError(w, http.StatusConflict, "provider id is reserved for WorkBuddy subscriptions")
			return
		}
		if core.IsACPProvider(id) {
			writeError(w, http.StatusConflict, "provider id "+id+" is reserved for Antigravity; choose another id")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next(w, r)
	}
}

type subscriptionView struct {
	ID       string                `json:"id"`
	SignedIn bool                  `json:"signedIn"`
	Conflict bool                  `json:"conflict"` // a models.json provider already uses this ID
	Models   []piruntime.ModelSpec `json:"models"`
}

func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	dir := s.agentDir()
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	enabled, err := piruntime.SubscriptionModels(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	accounts := piruntime.SubscriptionAccounts(dir)
	views := []subscriptionView{}
	for _, id := range piruntime.SubscriptionProviders {
		_, conflict := mf.Providers[id]
		models := enabled[id]
		if models == nil {
			models = []piruntime.ModelSpec{}
		}
		views = append(views, subscriptionView{ID: id, SignedIn: accounts[id], Conflict: conflict, Models: models})
	}
	var login any
	subscriptionLogins.Lock()
	for _, l := range subscriptionLogins.byID {
		if l.AgentDir() == dir && l.Running() {
			login = l.State()
		}
	}
	subscriptionLogins.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"supported": piruntime.SubscriptionSignInSupported, "providers": views, "login": login})
}

func (s *Server) subscriptionID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !piruntime.IsSubscriptionProvider(id) {
		writeError(w, http.StatusNotFound, "unknown subscription provider")
		return "", false
	}
	return id, true
}

func (s *Server) handleStartSubscriptionLogin(w http.ResponseWriter, r *http.Request) {
	id, ok := s.subscriptionID(w, r)
	if !ok {
		return
	}
	var req struct {
		Browser *bool `json:"browser"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	dir := s.agentDir()
	// Replace an earlier sign-in only after its Pi exited: it may still hold
	// the loopback callback port. Never wait while holding the registry lock.
	subscriptionLogins.Lock()
	var previous []*piruntime.OAuthLogin
	for key, l := range subscriptionLogins.byID {
		if l.AgentDir() != dir {
			continue
		}
		if l.Running() {
			previous = append(previous, l)
		} else {
			delete(subscriptionLogins.byID, key)
		}
	}
	subscriptionLogins.Unlock()
	for _, l := range previous {
		l.Cancel()
		select {
		case <-l.Done():
		case <-time.After(8 * time.Second):
		}
	}
	subscriptionLogins.Lock()
	defer subscriptionLogins.Unlock()
	for _, l := range subscriptionLogins.byID {
		if l.AgentDir() == dir && l.Running() {
			writeError(w, http.StatusConflict, "another sign-in is still running; cancel it and try again")
			return
		}
	}
	// Checked under the same lock as provider saves (guardSubscriptionProviderID).
	mf, err := piruntime.ReadModelsFile(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, conflict := mf.Providers[id]; conflict {
		writeError(w, http.StatusConflict, "an API-key provider already uses the id "+id+"; rename or delete it before signing in")
		return
	}
	login, err := piruntime.StartOAuthLogin(s.services.PiPath, dir, id, req.Browser == nil || *req.Browser)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	subscriptionLogins.byID[login.ID()] = login
	writeJSON(w, http.StatusOK, login.State())
}

func (s *Server) subscriptionLogin(w http.ResponseWriter, r *http.Request) *piruntime.OAuthLogin {
	subscriptionLogins.Lock()
	l := subscriptionLogins.byID[r.PathValue("login")]
	subscriptionLogins.Unlock()
	if l == nil || l.AgentDir() != s.agentDir() {
		writeError(w, http.StatusNotFound, "sign-in not found")
		return nil
	}
	return l
}

func (s *Server) handleSubscriptionLoginState(w http.ResponseWriter, r *http.Request) {
	if l := s.subscriptionLogin(w, r); l != nil {
		writeJSON(w, http.StatusOK, l.State())
	}
}

func (s *Server) handleSubscriptionLoginInput(w http.ResponseWriter, r *http.Request) {
	l := s.subscriptionLogin(w, r)
	if l == nil {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req) != nil {
		writeError(w, http.StatusBadRequest, "text required")
		return
	}
	if err := l.Submit(req.Text); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, l.State())
}

func (s *Server) handleSubscriptionLoginCancel(w http.ResponseWriter, r *http.Request) {
	if l := s.subscriptionLogin(w, r); l != nil {
		l.Cancel()
		writeJSON(w, http.StatusOK, l.State())
	}
}

func (s *Server) handleSubscriptionCatalog(w http.ResponseWriter, r *http.Request) {
	id, ok := s.subscriptionID(w, r)
	if !ok {
		return
	}
	if !piruntime.SubscriptionAccounts(s.agentDir())[id] {
		writeError(w, http.StatusConflict, "sign in first")
		return
	}
	models, err := piruntime.SubscriptionCatalog(r.Context(), s.services.PiPath, s.agentDir(), id)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleSaveSubscriptionModels(w http.ResponseWriter, r *http.Request) {
	id, ok := s.subscriptionID(w, r)
	if !ok {
		return
	}
	var req struct {
		Models []piruntime.ModelSpec `json:"models"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req) != nil || req.Models == nil {
		writeError(w, http.StatusBadRequest, "models required")
		return
	}
	if err := piruntime.SaveSubscriptionModels(s.agentDir(), id, req.Models); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

// Sign-out keeps the enabled-model list so signing in again restores it;
// those models disappear from Bot pickers while signed out.
func (s *Server) handleSubscriptionLogout(w http.ResponseWriter, r *http.Request) {
	id, ok := s.subscriptionID(w, r)
	if !ok {
		return
	}
	if err := piruntime.SubscriptionSignOut(r.Context(), s.services.PiPath, s.agentDir(), id); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}
