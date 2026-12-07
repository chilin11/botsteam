package remoteaccess

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/safefile"
)

func pairingManager(t *testing.T) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "remote-access.json")
	m, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.OpenPairing("Mac", "https://bots.example.com"); !errors.Is(err, ErrPairingUnavailable) {
		t.Fatal("pairing opened while remote access is off and has no address")
	}
	on, address := true, "https://bots.example.com"
	if _, err = m.Configure(m.View().Revision, &on, &address, false); err != nil {
		t.Fatal(err)
	}
	return m, path
}

func TestPairingIssuesRevocableDeviceSessions(t *testing.T) {
	m, path := pairingManager(t)
	offer, err := m.OpenPairing("Chi's Mac\x00", "https://bots.example.com")
	if err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(offer.Link)
	if err != nil || link.Scheme != "https" || link.Host != "bots.example.com" || link.Path != "/remote-pair.html" || link.RawQuery != "" {
		t.Fatalf("pairing link must be the HTTPS origin with a fragment only: %q", offer.Link)
	}
	fragment, _ := url.ParseQuery(link.Fragment)
	if fragment.Get("v") != "1" || !strings.HasPrefix(fragment.Get("code"), "btp_") || fragment.Get("name") != "Chi's Mac" {
		t.Fatalf("unexpected fragment %q", link.Fragment)
	}
	if len(offer.Code) != 6 || strings.Trim(offer.Code, "0123456789") != "" {
		t.Fatal("manual code must be six digits")
	}
	if status := m.PairingStatus(); !status.Active || status.Device != nil {
		t.Fatal("window not reported active")
	}

	// The QR secret and the manual code both redeem, but only once.
	token, device, err := m.Redeem(fragment.Get("code"), "  Pixel\n9  ")
	if err != nil || !validToken(token) || token == m.View().Token || device.Name != "Pixel 9" {
		t.Fatal("redeem failed", err, device.Name)
	}
	if _, _, err = m.Redeem(offer.Code, "again"); !errors.Is(err, ErrPairingInvalid) {
		t.Fatal("pairing window redeemed twice")
	}
	if status := m.PairingStatus(); status.Active || status.Device == nil || status.Device.ID != device.ID {
		t.Fatal("redeemed device not reported to the desktop")
	}
	devicesPath := filepath.Join(filepath.Dir(path), "remote-devices.json")
	raw, _ := os.ReadFile(devicesPath)
	if info, _ := os.Stat(devicesPath); !safefile.PrivateRegular(devicesPath, info) || strings.Contains(string(raw), token) {
		t.Fatal("devices file must be private and store only a Token hash")
	}

	cookie, identity, err := m.Login("bots.example.com", token)
	if err != nil || identity.DeviceID != device.ID || identity.Revoked == nil {
		t.Fatal("device Token did not sign in", err)
	}
	reloaded, err := New(path)
	if err != nil || len(reloaded.Devices()) != 1 {
		t.Fatal("device did not survive restart", err)
	}
	if got, ok := reloaded.Authenticate("bots.example.com", cookie, ""); !ok || got.DeviceID != device.ID {
		t.Fatal("device session did not survive restart")
	}
	if _, ok := m.Authenticate("other.example.com", cookie, ""); ok {
		t.Fatal("device cookie not host-bound")
	}
	if _, ok := m.Authenticate("bots.example.com", "", token); ok {
		t.Fatal("device Token must not act as a bearer")
	}
	forged := strings.Replace(cookie, device.ID, strings.Repeat("a", 32), 1)
	if _, ok := m.Authenticate("bots.example.com", forged, ""); ok {
		t.Fatal("device ID is not covered by the signature")
	}

	// Rotating the shared Token ends sessions but keeps the device paired.
	if _, err = m.Configure(m.View().Revision, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Authenticate("bots.example.com", cookie, ""); ok {
		t.Fatal("rotation did not end device sessions")
	}
	cookie, identity, err = m.Login("bots.example.com", token)
	if err != nil {
		t.Fatal("paired device could not sign in again after rotation", err)
	}

	if err = m.Revoke(device.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-identity.Revoked:
	case <-time.After(time.Second):
		t.Fatal("revocation did not close open streams")
	}
	if _, ok := m.Authenticate("bots.example.com", cookie, ""); ok {
		t.Fatal("revoked device session accepted")
	}
	if _, _, err = m.Login("bots.example.com", token); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("revoked device Token accepted")
	}
	if err = m.Revoke(device.ID); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatal("second revoke reported success")
	}
	if reloaded, _ = New(path); len(reloaded.Devices()) != 0 {
		t.Fatal("revocation not persisted")
	}
}

func TestPairingWindowBurnsAndExpires(t *testing.T) {
	m, _ := pairingManager(t)
	offer, _ := m.OpenPairing("Mac", "https://bots.example.com")
	for i := 0; i < maxPairAttempts; i++ {
		if _, _, err := m.Redeem("000000x", "guess"); !errors.Is(err, ErrPairingInvalid) {
			t.Fatal("wrong code accepted")
		}
	}
	if _, _, err := m.Redeem(offer.Code, "late"); !errors.Is(err, ErrPairingInvalid) {
		t.Fatal("window survived repeated wrong guesses")
	}

	offer, _ = m.OpenPairing("Mac", "https://bots.example.com")
	m.mu.Lock()
	m.pairing.expires = time.Now().Add(-time.Second)
	m.mu.Unlock()
	if _, _, err := m.Redeem(offer.Code, "late"); !errors.Is(err, ErrPairingInvalid) {
		t.Fatal("expired window accepted")
	}

	offer, _ = m.OpenPairing("Mac", "https://bots.example.com")
	off := false
	if _, err := m.Configure(m.View().Revision, &off, nil, false); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := m.Configure(m.View().Revision, &on, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Redeem(offer.Code, "after toggle"); !errors.Is(err, ErrPairingInvalid) {
		t.Fatal("pairing survived disabling remote access")
	}

	offer, _ = m.OpenPairing("Mac", "https://bots.example.com")
	m.ClosePairing()
	if _, _, err := m.Redeem(offer.Code, "cancelled"); !errors.Is(err, ErrPairingInvalid) {
		t.Fatal("cancelled window accepted")
	}
}

func TestPairingDeviceLimitAndCorruptFile(t *testing.T) {
	m, path := pairingManager(t)
	for i := 0; i < MaxDevices; i++ {
		offer, _ := m.OpenPairing("Mac", "https://bots.example.com")
		if _, _, err := m.Redeem(offer.Code, "phone"); err != nil {
			t.Fatal(i, err)
		}
	}
	offer, _ := m.OpenPairing("Mac", "https://bots.example.com")
	if _, _, err := m.Redeem(offer.Code, "one too many"); !errors.Is(err, ErrTooManyDevices) {
		t.Fatal("device limit not enforced")
	}
	devices := filepath.Join(filepath.Dir(path), "remote-devices.json")
	if err := os.Chmod(devices, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("shared-readable devices file accepted")
	}
	if err := os.WriteFile(devices, []byte(`{"devices":[{"id":"x","name":"n","token_hash":"y","created_at":1,"last_seen_at":1}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(devices, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path); err == nil {
		t.Fatal("malformed device record accepted")
	}
}

func TestLANHostsAndLANPairing(t *testing.T) {
	for host, want := range map[string]bool{
		"192.168.1.5:8099": true, "10.0.0.2": true, "172.16.4.1:80": true, "100.101.102.103:8099": true,
		"8.8.8.8:8099": false, "127.0.0.1:8099": false, "bots.local:8099": false, "192.168.1.5:0": false,
		"192.168.1.5:08099": false, "[fd00::1]:8099": false, "192.168.001.005:8099": false, "": false,
	} {
		if got := IsLANHost(host); got != want {
			t.Errorf("IsLANHost(%q) = %v", host, got)
		}
	}
	m, path := pairingManager(t)
	lanOrigin := "http://192.168.1.5:8099"
	if _, err := m.OpenPairing("Mac", lanOrigin); !errors.Is(err, ErrPairingUnavailable) {
		t.Fatal("LAN pairing opened while LAN access is off")
	}
	before := m.View()
	changed := m.LANChanged()
	view, err := m.ConfigureLAN(before.Revision, true)
	if err != nil || !view.LANEnabled || sessionRevision(view) != sessionRevision(before) {
		t.Fatal("enabling LAN must not revoke HTTPS sessions", err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("LAN switch not signalled")
	}
	if _, err = m.ConfigureLAN(before.Revision, false); !errors.Is(err, ErrConflict) {
		t.Fatal("stale LAN switch accepted")
	}
	if reloaded, _ := New(path); !reloaded.View().LANEnabled {
		t.Fatal("LAN switch not persisted")
	}
	if _, err = m.OpenPairing("Mac", "http://8.8.8.8:8099"); !errors.Is(err, ErrPairingUnavailable) {
		t.Fatal("public cleartext origin accepted for pairing")
	}
	offer, err := m.OpenPairing("Mac", lanOrigin)
	if err != nil || !strings.HasPrefix(offer.Link, lanOrigin+"/remote-pair.html#") {
		t.Fatal("LAN pairing link", err, offer.Link)
	}
	token, _, err := m.Redeem(offer.Code, "Pixel")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.LoginWith("192.168.1.5:8099", m.View().Token, false); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("shared Token accepted where only device Tokens are allowed")
	}
	if _, _, err = m.LoginWith("192.168.1.5:8099", token, false); err != nil {
		t.Fatal("device Token rejected over LAN", err)
	}
	offer, _ = m.OpenPairing("Mac", lanOrigin)
	if _, err = m.ConfigureLAN(m.View().Revision, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = m.Redeem(offer.Code, "late"); !errors.Is(err, ErrPairingInvalid) {
		t.Fatal("LAN pairing window survived turning LAN off")
	}
}
