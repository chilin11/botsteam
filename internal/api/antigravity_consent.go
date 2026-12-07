package api

import (
	"botsteam/internal/acp"
	"net/http"
)

func (s *Server) handleAntigravityConsent(w http.ResponseWriter, r *http.Request) {
	// This is an account authorization change, not a model/runtime operation.
	// Require CSRF even if a trusted local caller also presents the login bearer.
	if !equal(r.Header.Get("X-Botsteam-CSRF"), s.security.csrf) {
		writeError(w, http.StatusForbidden, "CSRF token required")
		return
	}
	var body struct {
		Consented *bool `json:"consented"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if decode(r, &body) != nil || body.Consented == nil {
		writeError(w, http.StatusBadRequest, "consented must be true or false")
		return
	}
	s.antigravityAction(w, r, false, func(m *acp.Manager) error { return m.SetLocalAccountConsent(*body.Consented) })
}
