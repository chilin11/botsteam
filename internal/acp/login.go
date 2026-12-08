package acp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"regexp"
	"sync"
	"time"

	"botsteam/internal/safefile"
)

var googleAuthURL = regexp.MustCompile(`https://accounts\.google\.com/[^\s"'<>]+`)

// StartLogin runs agy's own interactive Google sign-in (`antigravity acp --login`).
// agy opens the browser and stores the credential itself; BotsTeam never sees
// a token. The printed Google URL is surfaced only as a fallback link.
func (m *Manager) StartLogin() error {
	ctx := context.Background()
	target, resume, err := m.quiesceQuota(ctx, "")
	if err != nil {
		return err
	}
	defer resume()
	h, release, err := target.leaseAccountForRuntime(ctx, true)
	if err != nil {
		return err
	}
	if err = h.startLoginLeased(release); err != nil {
		release()
	}
	return err
}

func (m *Manager) startLoginLeased(release func()) error {
	cmd, err := m.command("--login")
	if err != nil {
		return err
	}
	if err = m.preparePrivateRuntime(); err != nil {
		return err
	}
	tmp, err := safefile.CreatePrivateDir(m.tempRoot(), "login-")
	if err != nil {
		return err
	}
	cmd.Env = m.environment(cmd.Env, tmp)
	cmd.Dir = m.privateRoot()
	if err = m.protect(cmd); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		os.RemoveAll(tmp)
		return err
	}
	flow, err := newLoginFlow()
	if err != nil {
		_ = stdin.Close()
		os.RemoveAll(tmp)
		return err
	}
	r := m.root()
	r.pool.mu.Lock()
	err = m.clearQuotaLocked()
	r.pool.mu.Unlock()
	if err != nil {
		_ = stdin.Close()
		os.RemoveAll(tmp)
		return err
	}
	sup, err := m.startAccountProcess(cmd)
	if err != nil {
		os.RemoveAll(tmp)
		if errors.Is(err, ErrIsolationUnverified) {
			return err
		}
		return errors.New("could not start Antigravity sign-in")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	m.mu.Lock()
	m.login = &TaskState{State: "running", Phase: "browser", Flow: flow}
	m.submit = func(code string) error { _, err := io.WriteString(stdin, code+"\n"); return err }
	m.cancel = cancel
	m.mu.Unlock()
	var wg sync.WaitGroup
	scan := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			if u := googleAuthURL.FindString(sc.Text()); u != "" {
				if parsed, err := url.Parse(u); err == nil && parsed.Host == "accounts.google.com" && len(u) <= 16384 {
					m.mu.Lock()
					if m.login != nil && m.login.URL == "" {
						m.login.URL = u
						if parsed.Query().Get("redirect_uri") == "https://antigravity.google/oauth-callback" {
							m.login.Phase = "code"
						}
					}
					m.mu.Unlock()
				}
			}
		}
	}
	wg.Add(2)
	go scan(stdout)
	go scan(stderr)
	go func() {
		defer release()
		defer cancel()
		select {
		case <-sup.Done():
		case <-ctx.Done():
			stopCtx, stop := context.WithTimeout(context.Background(), 8*time.Second)
			_ = sup.Stop(stopCtx)
			stop()
		}
		_ = stdin.Close()
		wg.Wait()
		waitErr := sup.Wait()
		cleanupErr := sup.CleanupError()
		m.cleanupAfterProcess(tmp, sup.Done(), sup.CleanupError, cleanupErr)
		state := TaskState{State: "done"}
		switch {
		case cleanupErr != nil:
			state = TaskState{State: "failed", Error: cleanupErr.Error()}
		case errors.Is(ctx.Err(), context.Canceled):
			state = TaskState{State: "cancelled"}
		case ctx.Err() != nil:
			state = TaskState{State: "failed", Error: "sign-in timed out"}
		case waitErr != nil:
			state = TaskState{State: "failed", Error: "Antigravity sign-in did not complete"}
		}
		// Keep selection locked and login marked running until the same mounted
		// account has published its probe, not merely until OAuth exits.
		if state.State == "done" {
			refreshCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
			probe, err := m.refreshLeased(refreshCtx)
			if err != nil || probe.SignedIn == nil || !*probe.SignedIn {
				state = TaskState{State: "failed", Error: "Google sign-in completed but this account could not be confirmed; check sign-in and models"}
			}
			stop()
		}
		m.mu.Lock()
		m.login, m.cancel, m.submit = &state, nil, nil
		m.mu.Unlock()
	}()
	return nil
}

// CancelLogin stops an in-progress sign-in.
func (m *Manager) CancelLogin() {
	if m.owner == nil {
		h, e := m.activeHandle("", false)
		if e == nil {
			h.CancelLogin()
		}
		return
	}
	m.mu.Lock()
	cancel := m.cancel
	m.submit = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
