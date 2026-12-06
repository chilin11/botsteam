package acp

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

func newLoginFlow() (string, error) {
	var b [16]byte
	_, err := rand.Read(b[:])
	return hex.EncodeToString(b[:]), err
}

var authorizationCode = regexp.MustCompile(`^[A-Za-z0-9_./~+-]+$`)

// SubmitLoginCode hands a single line to the official subprocess. Do not log,
// persist or echo it and never deliver a late response to a newer login.
func (m *Manager) SubmitLoginCode(flow, code string) error {
	code = strings.TrimSpace(code)
	if len(code) > 2048 || !authorizationCode.MatchString(code) {
		return errors.New("paste only the authorization code shown by Google, not the full URL")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if flow == "" || m.login == nil || m.login.State != "running" || m.login.Phase != "code" || m.login.Flow != flow || m.submit == nil {
		return errors.New("this sign-in is no longer waiting for a code")
	}
	send := m.submit
	m.submit = nil
	m.login.Phase = "checking"
	if err := send(code); err != nil {
		return errors.New("could not deliver the response to Antigravity; start a new sign-in")
	}
	return nil
}
