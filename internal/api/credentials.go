package api

import (
	"botsteam/internal/credentialhost"
	"botsteam/internal/remotessh"
	"encoding/json"
	"net/http"
)

func (s *Server) credentialRoutes() {
	s.mux.HandleFunc("GET /api/credential-host/poll", func(w http.ResponseWriter, r *http.Request) {
		if s.services.Remote == nil || s.services.Remote.opts.Credentials == nil {
			w.WriteHeader(204)
			return
		}
		out := s.services.Remote.opts.Credentials.Poll(r.Context())
		if out == nil {
			w.WriteHeader(204)
			return
		}
		writeJSON(w, 200, out)
		out.Secret = ""
	})
	s.mux.HandleFunc("POST /api/credential-host/result", func(w http.ResponseWriter, r *http.Request) {
		var out credentialhost.Result
		if decode(r, &out) != nil {
			writeError(w, 400, "invalid credential host result")
			return
		}
		defer func() { out.Secret = "" }()
		if s.services.Remote == nil || s.services.Remote.opts.Credentials == nil || !s.services.Remote.opts.Credentials.Complete(out) {
			writeError(w, 409, "credential request is no longer active")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	s.mux.HandleFunc("GET /api/ssh/credentials/pending", func(w http.ResponseWriter, r *http.Request) {
		out := []credentialhost.Prompt{}
		if s.services.Remote != nil && s.services.Remote.opts.Credentials != nil {
			out = s.services.Remote.opts.Credentials.Pending()
		}
		writeJSON(w, 200, out)
	})
	s.mux.HandleFunc("POST /api/ssh/credentials/requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Secret string `json:"secret"`
			Cancel bool   `json:"cancel"`
		}
		if decode(r, &in) != nil {
			writeError(w, 400, "invalid credential input")
			return
		}
		defer func() { in.Secret = "" }()
		if s.services.Remote == nil || s.services.Remote.opts.Credentials == nil || !s.services.Remote.opts.Credentials.Answer(r.PathValue("id"), in.Secret, in.Cancel) {
			writeError(w, 409, "credential prompt expired, already answered, or invalid password")
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	})
	s.mux.HandleFunc("POST /api/ssh/connections/{id}/forget-credentials", s.handleForgetSSHCredentials)
	s.mux.HandleFunc("POST /api/ssh/profiles/{id}/forget-credentials", s.handleForgetSSHProfileCredentials)
}
func (s *Server) forgetSSHAccount(w http.ResponseWriter, r *http.Request, p remotessh.Profile) {
	vault := s.services.Remote.opts.Credentials
	if vault == nil {
		writeError(w, 503, "credential service unavailable")
		return
	}
	// Forget is account-wide and needs no live connection or trust bypass.
	scope := remotessh.CredentialScope(p, "forget-only", "ssh-password", "")
	if err := vault.ForgetAccount(r.Context(), scope); err != nil {
		writeError(w, 503, "session credentials cleared; desktop vault unavailable, saved credentials may remain")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) handleForgetSSHCredentials(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	svc := s.services.Remote
	svc.mu.RLock()
	p, ok := svc.profiles[r.PathValue("id")]
	svc.mu.RUnlock()
	if !ok {
		writeError(w, 404, "SSH connection unavailable")
		return
	}
	s.forgetSSHAccount(w, r, p)
}
func (s *Server) handleForgetSSHProfileCredentials(w http.ResponseWriter, r *http.Request) {
	if !s.sshAvailable(w) {
		return
	}
	record, err := s.store.GetSSHProfile(r.Context(), r.PathValue("id"))
	var config sshProfileConfig
	if err != nil || record == nil || json.Unmarshal(record.Config, &config) != nil {
		writeError(w, 404, "SSH profile unavailable")
		return
	}
	s.forgetSSHAccount(w, r, config.Profile)
}
