package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/remoteaccess"
)

const (
	notificationLeaseTTL           = 30 * time.Second
	notificationMaxLeases          = 256
	notificationMaxPrincipalLeases = 32
)

type notificationAuthKey struct{}

type notificationAuth struct {
	principal string
	desktop   bool
	remote    remoteaccess.Identity
	lanOff    <-chan struct{}
}

func remoteNotificationAuth(id remoteaccess.Identity, lanOff <-chan struct{}) notificationAuth {
	principal := "remote-bearer"
	switch {
	case id.DeviceID != "":
		principal = "remote-device:" + id.DeviceID
	case !id.Bearer:
		// Different shared-token browser sessions cannot clear each other's
		// leases. Never retain the authentication cookie or CSRF itself.
		hash := sha256.Sum256([]byte(id.CSRF))
		principal = "remote-session:" + hex.EncodeToString(hash[:])
	}
	id.CSRF = ""
	return notificationAuth{principal: principal, remote: id, lanOff: lanOff}
}

func (a notificationAuth) valid(now time.Time) bool {
	if a.principal == "" || !a.remote.Expires.IsZero() && !now.Before(a.remote.Expires) {
		return false
	}
	select {
	case <-a.remote.Changed:
		return false
	case <-a.remote.Revoked:
		return false
	case <-a.lanOff:
		return false
	default:
		return true
	}
}

type notificationView struct {
	ProjectID      string `json:"project_id"`
	ConversationID string `json:"conversation_id"`
	EmployeeID     string `json:"employee_id"`
}

type notificationPresenceView struct {
	DesktopActive bool               `json:"desktop_active"`
	Viewing       []notificationView `json:"viewing"`
}

type notificationLeaseKey struct{ principal, client string }

type notificationLease struct {
	auth        notificationAuth
	expires     time.Time
	recentInput bool
	view        notificationView
}

type notificationPresence struct {
	mu     sync.Mutex
	leases map[notificationLeaseKey]notificationLease
	now    func() time.Time // nil uses the monotonic time component of time.Now
}

func (p *notificationPresence) pruneLocked() time.Time {
	now := time.Now()
	if p.now != nil {
		now = p.now()
	}
	for key, lease := range p.leases {
		if !now.Before(lease.expires) || !lease.auth.valid(now) {
			delete(p.leases, key)
		}
	}
	return now
}

func (p *notificationPresence) update(auth notificationAuth, client string, foreground, recentInput bool, view notificationView) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.pruneLocked()
	if !auth.valid(now) {
		return http.StatusUnauthorized
	}
	key := notificationLeaseKey{auth.principal, client}
	if !foreground {
		delete(p.leases, key)
		return http.StatusOK
	}
	if _, exists := p.leases[key]; !exists {
		count := 0
		for k := range p.leases {
			if k.principal == auth.principal {
				count++
			}
		}
		if len(p.leases) >= notificationMaxLeases || count >= notificationMaxPrincipalLeases {
			return http.StatusServiceUnavailable
		}
	}
	if p.leases == nil {
		p.leases = make(map[notificationLeaseKey]notificationLease)
	}
	p.leases[key] = notificationLease{auth, now.Add(notificationLeaseTTL), recentInput, view}
	return http.StatusOK
}

func (p *notificationPresence) snapshot() notificationPresenceView {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked()
	out := notificationPresenceView{Viewing: []notificationView{}}
	seen := map[notificationView]bool{}
	for _, lease := range p.leases {
		out.DesktopActive = out.DesktopActive || lease.auth.desktop && lease.recentInput
		view := lease.view
		if view.ProjectID != "" && (view.ConversationID != "" || view.EmployeeID != "") && !seen[view] {
			seen[view] = true
			out.Viewing = append(out.Viewing, view)
		}
	}
	sort.Slice(out.Viewing, func(i, j int) bool {
		a, b := out.Viewing[i], out.Viewing[j]
		if a.ProjectID != b.ProjectID {
			return a.ProjectID < b.ProjectID
		}
		if a.ConversationID != b.ConversationID {
			return a.ConversationID < b.ConversationID
		}
		return a.EmployeeID < b.EmployeeID
	})
	return out
}

func (s *Server) handleNotificationPresence(w http.ResponseWriter, r *http.Request) {
	var serverID, clientID string
	var foreground, recentInput *bool
	var view notificationView
	ok := decodeNotificationObject(w, r, map[string]any{
		"server_id": &serverID, "client_id": &clientID, "foreground": &foreground, "recent_input": &recentInput,
		"project_id": &view.ProjectID, "conversation_id": &view.ConversationID, "employee_id": &view.EmployeeID,
	})
	clientID = strings.ToLower(clientID)
	if !ok || !notificationHexID(serverID) || !notificationHexID(clientID) || foreground == nil || recentInput == nil ||
		!notificationReference(view.ProjectID) || !notificationReference(view.ConversationID) || !notificationReference(view.EmployeeID) ||
		view.ProjectID == "" && (view.ConversationID != "" || view.EmployeeID != "") {
		writeError(w, 400, "invalid notification presence")
		return
	}
	auth, _ := r.Context().Value(notificationAuthKey{}).(notificationAuth)
	if auth.principal == "" {
		writeError(w, 401, "login required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), notificationTimeout)
	defer cancel()
	server, err := s.store.NotificationServerID(ctx)
	if err != nil {
		writeNotificationUnavailable(w)
		return
	}
	if serverID != server {
		writeError(w, 409, "notification server changed; refresh before retrying")
		return
	}
	if view.ConversationID != "" {
		view.EmployeeID = "" // employee is a fallback only for legacy direct chats
	}
	switch s.notificationPresence.update(auth, clientID, *foreground, *recentInput, view) {
	case 200:
		writeJSON(w, 200, map[string]any{"ok": true, "ttl_seconds": int(notificationLeaseTTL / time.Second)})
	case 401:
		writeError(w, 401, "login required")
	default:
		writeError(w, 503, "notification presence capacity reached; retry later")
	}
}
