package api

import (
	"botsteam/internal/acp"
	"net/http"
)

func (s *Server) registerACPLoginActions() {
	s.mux.HandleFunc("POST /api/antigravity/login/code", s.handleAntigravityCode)
	s.mux.HandleFunc("POST /api/antigravity/logout", func(w http.ResponseWriter, r *http.Request) {
		s.antigravityAction(w, r, true, func(m *acp.Manager) error { return m.Logout(r.Context()) })
	})
}

// This local-only endpoint shares the /api/antigravity remote deny rule and
// the normal same-origin/CSRF checks. Never include request content in errors.
func (s *Server) handleAntigravityCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	m := s.antigravity(w)
	if m == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 5<<10)
	var req struct {
		Account string `json:"account"`
		Flow    string `json:"flow"`
		Code    string `json:"code"`
	}
	if decode(r, &req) != nil || req.Account == "" || req.Flow == "" {
		writeError(w, http.StatusBadRequest, "invalid Antigravity sign-in response")
		return
	}
	h, err := m.AccountForAction(req.Account)
	if err == nil {
		err = h.SubmitLoginCode(req.Flow, req.Code)
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
}
