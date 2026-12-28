package piruntime

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// OAuthLoginTimeout bounds one interactive subscription sign-in.
const OAuthLoginTimeout = 10 * time.Minute

const maxLoginTranscript = 64 * 1024

// OAuthLoginState is what the UI renders. It never contains token values;
// text the user submitted is masked in every echoed line.
type OAuthLoginState struct {
	ID              string   `json:"id"`
	Provider        string   `json:"provider"`
	Status          string   `json:"status"` // running | succeeded | failed | cancelled
	AuthURL         string   `json:"authUrl,omitempty"`
	VerificationURI string   `json:"verificationUri,omitempty"`
	UserCode        string   `json:"userCode,omitempty"`
	Prompt          string   `json:"prompt,omitempty"`
	Lines           []string `json:"lines"`
	Error           string   `json:"error,omitempty"`
}

// OAuthLogin drives native `pi auth login <provider>` on a pseudo-terminal.
// Pi performs the provider's OAuth flow (PKCE, loopback callback, device code
// or pasted code) and writes the credential through the linked auth.json. Pi
// never opens a browser itself here: the no-op `open` shim on PATH leaves that
// to the UI, which may be on another device than this backend.
type OAuthLogin struct {
	id, provider, agentDir, dir string
	cmd                         *exec.Cmd
	master                      *os.File
	done, writer                chan struct{}
	mu                          sync.Mutex
	raw                         []byte
	secrets                     []string
	status, failure             string
	cancelled                   bool
}

// StartOAuthLogin begins a sign-in. browser=false asks Pi for its headless
// method (device code or copy-the-code) instead of the loopback callback.
func StartOAuthLogin(piPath, agentDir, provider string, browser bool) (*OAuthLogin, error) {
	if !IsSubscriptionProvider(provider) {
		return nil, errors.New("unknown subscription provider")
	}
	if !SubscriptionSignInSupported {
		return nil, errors.New("subscription sign-in is not supported on this platform yet")
	}
	dir, err := sharedAuthDir(agentDir)
	if err != nil {
		return nil, err
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		_ = os.RemoveAll(dir)
		return nil, errors.New("prepare sign-in failed")
	}
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			_ = os.RemoveAll(dir)
			return nil, errors.New("prepare sign-in failed")
		}
	}
	args := []string{"auth", "login", provider}
	if !browser {
		args = append(args, "--no-browser")
	}
	cmd := exec.Command(piPath, args...)
	cmd.Dir = dir
	cmd.Env = piAuthEnv(dir, map[string]string{"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH")})
	cmd.WaitDelay = time.Second
	master, err := startInPTY(cmd)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, errors.New("start sign-in failed: " + RedactDiagnostic(err.Error()))
	}
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	l := &OAuthLogin{id: "login_" + hex.EncodeToString(id), provider: provider, agentDir: agentDir, dir: dir, cmd: cmd, master: master, done: make(chan struct{}), writer: make(chan struct{}, 1), status: "running"}
	read := make(chan struct{})
	go func() {
		defer close(read)
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if n > 0 {
				l.feed(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		waitErr := cmd.Wait()
		select {
		case <-read:
		case <-time.After(2 * time.Second):
		}
		_ = master.Close()
		_ = os.RemoveAll(dir)
		l.finish(waitErr)
		close(l.done)
	}()
	go func() {
		select {
		case <-l.done:
		case <-time.After(OAuthLoginTimeout):
			l.Cancel()
		}
	}()
	return l, nil
}

func (l *OAuthLogin) ID() string            { return l.id }
func (l *OAuthLogin) Provider() string      { return l.provider }
func (l *OAuthLogin) Done() <-chan struct{} { return l.done }
func (l *OAuthLogin) AgentDir() string      { return l.agentDir }
func (l *OAuthLogin) running() bool         { return l.status == "running" }
func (l *OAuthLogin) Running() bool         { l.mu.Lock(); defer l.mu.Unlock(); return l.running() }
func (l *OAuthLogin) feed(b []byte) {
	l.mu.Lock()
	l.raw = trimTranscript(append(l.raw, b...))
	l.mu.Unlock()
}
func trimTranscript(raw []byte) []byte {
	if len(raw) <= maxLoginTranscript {
		return raw
	}
	raw = raw[len(raw)-maxLoginTranscript:]
	if i := strings.IndexByte(string(raw), '\n'); i >= 0 {
		raw = raw[i+1:]
	}
	return append([]byte(nil), raw...)
}

func (l *OAuthLogin) finish(waitErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines, cur := renderTerminal(l.raw)
	switch {
	case l.cancelled:
		l.status = "cancelled"
	case waitErr == nil && SubscriptionAccounts(l.agentDir)[l.provider]:
		l.status = "succeeded"
	default:
		l.status = "failed"
		l.failure = l.mask(loginFailure(append(lines, cur)))
	}
}

// loginFailure keeps Pi's last meaningful line, never a URL (state values).
func loginFailure(lines []string) string {
	last := ""
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.Contains(line, "://") {
			last = line
		}
	}
	last = RedactDiagnostic(last)
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300]) + "…"
	}
	if last == "" {
		return "sign-in failed"
	}
	return last
}

// Submit answers the prompt Pi is showing (a pasted code or redirect URL, an
// Enterprise domain, or a numbered choice). An empty answer is allowed.
func (l *OAuthLogin) Submit(text string) error {
	text = strings.TrimSpace(text)
	if len(text) > 8192 || strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return errors.New("invalid input")
	}
	l.mu.Lock()
	if !l.running() || l.cancelled {
		l.mu.Unlock()
		return errors.New("sign-in already finished")
	}
	if len(text) >= 6 {
		l.secrets = append(l.secrets, text)
	}
	l.mu.Unlock()
	return l.writeInput([]byte(text+"\r"), 5*time.Second)
}

// writeInput never holds the state lock: a PTY whose reader stopped reading
// can block a write indefinitely. Writes are serialized; a stuck one keeps
// the slot until the master closes when Pi exits or is killed.
func (l *OAuthLogin) writeInput(b []byte, wait time.Duration) error {
	select {
	case l.writer <- struct{}{}:
	case <-time.After(wait):
		return errors.New("Pi is not reading input")
	}
	result := make(chan error, 1)
	go func() {
		_, err := l.master.Write(b)
		<-l.writer
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			return errors.New("send input failed")
		}
		return nil
	case <-time.After(wait):
		return errors.New("Pi is not reading input")
	}
}

// Cancel interrupts Pi (Ctrl-C), then terminates it if it does not exit.
// Termination depends on neither the state lock nor a writable PTY.
func (l *OAuthLogin) Cancel() {
	l.mu.Lock()
	if !l.running() || l.cancelled {
		l.mu.Unlock()
		return
	}
	l.cancelled = true
	l.mu.Unlock()
	go func() { _ = l.writeInput([]byte{3}, time.Second) }()
	go func() {
		for _, step := range []struct {
			wait time.Duration
			sig  os.Signal
		}{{2 * time.Second, syscall.SIGTERM}, {3 * time.Second, os.Kill}} {
			select {
			case <-l.done:
				return
			case <-time.After(step.wait):
				_ = l.cmd.Process.Signal(step.sig)
			}
		}
	}()
}

func (l *OAuthLogin) mask(s string) string {
	for _, secret := range l.secrets {
		s = strings.ReplaceAll(s, secret, "••••••")
	}
	return RedactDiagnostic(s)
}

var deviceCodeLine = regexp.MustCompile(`^Open (https?://\S+) and enter code: (\S+)$`)

// State parses the terminal transcript into the sign-in steps the UI shows.
func (l *OAuthLogin) State() OAuthLoginState {
	l.mu.Lock()
	defer l.mu.Unlock()
	lines, cur := renderTerminal(l.raw)
	st := OAuthLoginState{ID: l.id, Provider: l.provider, Status: l.status, Error: l.failure, Lines: []string{}}
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "Open this URL to sign in:" && i+1 < len(lines) {
			if next := strings.TrimSpace(lines[i+1]); strings.HasPrefix(next, "https://") || strings.HasPrefix(next, "http://") {
				st.AuthURL = next
				i++
				continue
			}
		}
		if m := deviceCodeLine.FindStringSubmatch(line); m != nil {
			st.VerificationURI, st.UserCode = m[1], m[2]
			continue
		}
		// Hints about Pi's own browser launch or other CLI methods do not apply here.
		if line != "" && !strings.HasPrefix(line, "To use \"") && !strings.HasPrefix(line, "Other sign-in methods:") && !strings.HasPrefix(line, "A browser window should open") {
			st.Lines = append(st.Lines, l.mask(line))
		}
	}
	if len(st.Lines) > 12 {
		st.Lines = st.Lines[len(st.Lines)-12:]
	}
	if prompt := strings.TrimSpace(cur); l.running() && strings.HasSuffix(prompt, ":") {
		st.Prompt = l.mask(prompt)
	}
	return st
}

// renderTerminal applies the few terminal controls Pi's prompts emit (CR, BS,
// cursor-to-column, erase) and drops all other escape sequences. It returns
// the finished lines and the unterminated current line (an open prompt).
func renderTerminal(raw []byte) ([]string, string) {
	var lines []string
	var cur []rune
	for i := 0; i < len(raw); {
		c := raw[i]
		switch {
		case c == 0x1b && i+1 < len(raw) && raw[i+1] == '[':
			j := i + 2
			for j < len(raw) && (raw[j] < 0x40 || raw[j] > 0x7e) {
				j++
			}
			if j >= len(raw) {
				return lines, string(cur)
			}
			if raw[j] == 'G' {
				col, _ := strconv.Atoi(string(raw[i+2 : j]))
				if col < 1 {
					col = 1
				}
				if col-1 < len(cur) {
					cur = cur[:col-1]
				}
			}
			i = j + 1
		case c == 0x1b && i+1 < len(raw) && raw[i+1] == ']':
			j := i + 2
			for j < len(raw) && raw[j] != 0x07 && !(raw[j] == 0x1b && j+1 < len(raw) && raw[j+1] == '\\') {
				j++
			}
			if j < len(raw) && raw[j] == 0x1b {
				j++
			}
			i = j + 1
		case c == 0x1b:
			i += 2
		case c == '\r':
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i++
				continue
			}
			cur = cur[:0]
			i++
		case c == '\n':
			lines = append(lines, string(cur))
			cur = cur[:0]
			i++
		case c == '\b' || c == 0x7f:
			if len(cur) > 0 {
				cur = cur[:len(cur)-1]
			}
			i++
		case c < 0x20 && c != '\t':
			i++
		default:
			r, size := utf8.DecodeRune(raw[i:])
			if r == utf8.RuneError && size <= 1 && !utf8.FullRune(raw[i:]) {
				return lines, string(cur)
			}
			cur = append(cur, r)
			i += size
		}
	}
	return lines, string(cur)
}
