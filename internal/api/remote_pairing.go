package api

import (
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"botsteam/internal/remoteaccess"

	"rsc.io/qr"
)

// Phone pairing. The local desktop opens a two-minute window and shows a QR
// link plus a six-digit code; a phone or browser redeems either once over the
// remote HTTPS origin and receives its own device Token, which then signs in
// through the ordinary /api/remote-access/login flow.

type pairingQR struct {
	Size int      `json:"size"`
	Rows []string `json:"rows"` // "1" = dark module; drawn by the UI without HTML sinks
}

func qrMatrix(text string) (*pairingQR, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	out := &pairingQR{Size: code.Size, Rows: make([]string, code.Size)}
	for y := 0; y < code.Size; y++ {
		var row strings.Builder
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				row.WriteByte('1')
			} else {
				row.WriteByte('0')
			}
		}
		out.Rows[y] = row.String()
	}
	return out, nil
}

func computerName() string {
	name, err := os.Hostname()
	if err != nil {
		return "BotsTeam"
	}
	return strings.TrimSuffix(strings.TrimSuffix(name, ".local"), ".lan")
}

// lanPairingOrigin picks this computer's private IPv4 on an active, physical-
// looking interface plus the backend port. Tailscale's 100.64/10 is left to
// explicit manual entry, like upstream's separate tailnet route.
func (s *Server) lanPairingOrigin(r *http.Request) (string, error) {
	listen := s.services.ListenAddr
	if listen == "" {
		listen = r.Host // tests and direct embedding: the local UI's own port
	}
	host, portText, err := net.SplitHostPort(listen)
	port, perr := strconv.Atoi(portText)
	if err != nil || perr != nil {
		return "", errors.New("cannot determine the backend port")
	}
	if ip := net.ParseIP(host); s.services.ListenAddr != "" && ip != nil && ip.IsLoopback() {
		return "", errors.New("the backend listens on 127.0.0.1 only; restart it on 0.0.0.0 to allow LAN access")
	}
	interfaces, _ := net.Interfaces()
	var fallback string
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok || ipnet.IP.To4() == nil || !ipnet.IP.IsPrivate() {
				continue
			}
			origin, ok := remoteaccess.LANOrigin(ipnet.IP.To4(), port)
			if !ok {
				continue
			}
			name := strings.ToLower(iface.Name)
			if strings.HasPrefix(name, "en") || strings.HasPrefix(name, "eth") || strings.HasPrefix(name, "wl") {
				return origin, nil
			}
			if fallback == "" && !strings.HasPrefix(name, "bridge") && !strings.HasPrefix(name, "vmnet") && !strings.HasPrefix(name, "docker") && !strings.HasPrefix(name, "veth") && !strings.HasPrefix(name, "utun") {
				fallback = origin
			}
		}
	}
	if fallback == "" {
		return "", errors.New("no private LAN address found; connect this computer to Wi-Fi or Ethernet")
	}
	return fallback, nil
}

// Local-only (the remote branch blocks /api/remote-access/*).
func (s *Server) handleRemotePairing(w http.ResponseWriter, r *http.Request) {
	m := s.services.RemoteAccess
	if m == nil {
		writeError(w, 503, "remote access settings unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, m.PairingStatus())
	case http.MethodDelete:
		m.ClosePairing()
		writeJSON(w, 200, m.PairingStatus())
	default:
		var req struct {
			Route string `json:"route"` // "https" (saved address) or "lan"
		}
		if r.ContentLength != 0 && decode(r, &req) != nil {
			writeError(w, 400, "expected JSON with route https or lan")
			return
		}
		config := m.View()
		route := req.Route
		if route == "" {
			route = "https"
			if config.PublicURL == "" {
				route = "lan"
			}
		}
		var origin string
		switch route {
		case "https":
			origin = config.PublicURL
		case "lan":
			if !config.LANEnabled {
				writeError(w, 409, "turn on LAN access first")
				return
			}
			var err error
			if origin, err = s.lanPairingOrigin(r); err != nil {
				writeError(w, 409, err.Error())
				return
			}
		default:
			writeError(w, 400, "route must be https or lan")
			return
		}
		offer, err := m.OpenPairing(computerName(), origin)
		if errors.Is(err, remoteaccess.ErrPairingUnavailable) {
			writeError(w, 409, err.Error())
			return
		}
		if err != nil {
			writeError(w, 500, "could not open pairing")
			return
		}
		matrix, err := qrMatrix(offer.Link)
		if err != nil {
			m.ClosePairing()
			writeError(w, 500, "could not create pairing QR code")
			return
		}
		writeJSON(w, 200, map[string]any{"code": offer.Code, "expires_at": offer.ExpiresAt, "link": offer.Link, "qr": matrix, "route": route, "origin": origin})
	}
}

func (s *Server) handleRemoteDevices(w http.ResponseWriter, r *http.Request) {
	m := s.services.RemoteAccess
	if m == nil {
		writeError(w, 503, "remote access settings unavailable")
		return
	}
	if r.Method == http.MethodDelete {
		err := m.Revoke(r.PathValue("id"))
		if errors.Is(err, remoteaccess.ErrDeviceNotFound) {
			writeError(w, 404, err.Error())
			return
		}
		if err != nil {
			writeError(w, 500, "could not remove device")
			return
		}
	}
	writeJSON(w, 200, map[string]any{"devices": m.Devices()})
}

// Remote branch, already behind the HTTPS/public-Host/same-origin checks.
func (s *Server) redeemRemotePairing(w http.ResponseWriter, r *http.Request, m *remoteaccess.Manager) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "POST required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	var req struct {
		Credential string `json:"credential"`
		DeviceName string `json:"device_name"`
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") || decode(r, &req) != nil || req.Credential == "" || len(req.Credential) > 128 {
		writeError(w, 400, "expected JSON with a pairing code")
		return
	}
	token, device, err := m.Redeem(req.Credential, req.DeviceName)
	switch {
	case errors.Is(err, remoteaccess.ErrRateLimited):
		w.Header().Set("Retry-After", "60")
		writeError(w, 429, err.Error())
	case errors.Is(err, remoteaccess.ErrPairingInvalid):
		writeError(w, 401, err.Error())
	case errors.Is(err, remoteaccess.ErrTooManyDevices):
		writeError(w, 409, err.Error())
	case err != nil:
		writeError(w, 500, "could not complete pairing")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"token": token, "device_id": device.ID, "server_name": computerName()})
	}
}
