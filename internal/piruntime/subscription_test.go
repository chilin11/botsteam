package piruntime

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRenderTerminal(t *testing.T) {
	raw := "first\r\nsec\bcond\n\x1b]0;title\x07\x1b[1mbold\x1b[0m\n" +
		"Prompt: abc\r\x1b[1GPrompt: \x1b[0Jxyz\r\n" + "Paste here: (hint): \xe4\xbd"
	lines, cur := renderTerminal([]byte(raw))
	want := []string{"first", "second", "bold", "Prompt: xyz"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("lines %q", lines)
	}
	if cur != "Paste here: (hint): " {
		t.Fatalf("current line %q (incomplete UTF-8 must wait)", cur)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionModelsListedOnlyWhenSignedInAndUnshadowed(t *testing.T) {
	dir := t.TempDir()
	models, err := ListModels(dir)
	if err != nil || len(models) != 0 {
		t.Fatalf("missing models.json must be an empty list: %v %v", models, err)
	}
	codex := []ModelSpec{{ID: "gpt-x", Name: "GPT X", Reasoning: true, ContextWindow: 272000, MaxTokens: 128000}}
	if err := SaveSubscriptionModels(dir, "openai-codex", codex); err != nil {
		t.Fatal(err)
	}
	if err := SaveSubscriptionModels(dir, "anthropic", []ModelSpec{{ID: "claude-x", Reasoning: true}}); err != nil {
		t.Fatal(err)
	}
	if err := SaveSubscriptionModels(dir, "custom", nil); err == nil {
		t.Fatal("unknown subscription provider accepted")
	}
	if models, _ = ListModels(dir); len(models) != 0 {
		t.Fatalf("models listed without a signed-in account: %+v", models)
	}
	writeFile(t, filepath.Join(dir, "auth.json"), `{"openai-codex":{"type":"oauth","access":"a","refresh":"r","expires":1},"anthropic":{"type":"oauth","access":"a","refresh":"r","expires":1},"xai":{"type":"api_key","key":"k"}}`)
	// A same-ID custom provider would receive the OAuth token at its own URL.
	writeFile(t, filepath.Join(dir, "models.json"), `{"providers":{"anthropic":{"api":"anthropic-messages","baseUrl":"https://proxy.example","apiKey":"k","models":[{"id":"proxy-model"}]}}}`)
	models, err = ListModels(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, m := range models {
		got = append(got, m.Provider+"/"+m.ID)
	}
	if strings.Join(got, ",") != "anthropic/proxy-model,openai-codex/gpt-x" {
		t.Fatalf("listed %v", got)
	}
	if accounts := SubscriptionAccounts(dir); !accounts["openai-codex"] || !accounts["anthropic"] || accounts["xai"] {
		t.Fatalf("accounts %v", accounts)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, subscriptionsFile))
	if strings.Contains(string(raw), `"refresh"`) {
		t.Fatal("credentials leaked into subscriptions.json")
	}
}

func TestRunSnapshotSharesCredentialStore(t *testing.T) {
	source := t.TempDir()
	writeFile(t, filepath.Join(source, "auth.json"), `{"v":1}`)
	snap, err := snapshotAgentConfig(source)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(snap)
	// What Pi does on refresh: write in place through the snapshot path.
	writeFile(t, filepath.Join(snap, "auth.json"), `{"v":2}`)
	if raw, _ := os.ReadFile(filepath.Join(source, "auth.json")); string(raw) != `{"v":2}` {
		t.Fatalf("refresh did not reach the central store: %s", raw)
	}
	writeFile(t, filepath.Join(source, "auth.json"), `not json`)
	if _, err := snapshotAgentConfig(source); err == nil {
		t.Fatal("invalid credential store must fail closed")
	}
}

func nativePi(t *testing.T) string {
	pi := os.Getenv("BOTSTEAM_PI_PATH")
	if pi == "" {
		t.Skip("set BOTSTEAM_PI_PATH for native sign-in")
	}
	if !SubscriptionSignInSupported {
		t.Skip("no pseudo-terminal on this platform")
	}
	t.Setenv("HOME", t.TempDir())
	return pi
}

func waitLogin(t *testing.T, l *OAuthLogin, ok func(OAuthLoginState) bool) OAuthLoginState {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if st := l.State(); ok(st) {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("sign-in state not reached: %+v", l.State())
	return OAuthLoginState{}
}

func TestNativeSubscriptionSignInPromptsAndCancels(t *testing.T) {
	pi := nativePi(t)
	for _, tc := range []struct {
		provider string
		browser  bool
		url      string
	}{{"anthropic", false, "https://claude.ai/oauth/authorize?"}, {"openai-codex", true, "https://auth.openai.com/oauth/authorize?"}} {
		t.Run(tc.provider, func(t *testing.T) {
			agent := t.TempDir()
			l, err := StartOAuthLogin(pi, agent, tc.provider, tc.browser)
			if err != nil {
				t.Fatal(err)
			}
			st := waitLogin(t, l, func(s OAuthLoginState) bool { return s.AuthURL != "" && s.Prompt != "" })
			if !strings.HasPrefix(st.AuthURL, tc.url) || st.Status != "running" {
				t.Fatalf("state %+v", st)
			}
			for _, line := range st.Lines {
				if strings.Contains(line, "://") && strings.Contains(line, "state=") {
					t.Fatalf("authorization URL repeated in lines: %q", line)
				}
			}
			if err := l.Submit("not-a-real-code\x1b"); err == nil {
				t.Fatal("control characters accepted")
			}
			l.Cancel()
			select {
			case <-l.Done():
			case <-time.After(15 * time.Second):
				t.Fatal("cancel did not stop Pi")
			}
			if st = l.State(); st.Status != "cancelled" || st.Prompt != "" {
				t.Fatalf("after cancel %+v", st)
			}
			if raw, _ := os.ReadFile(filepath.Join(agent, "auth.json")); string(raw) != "{}" {
				t.Fatalf("cancelled sign-in changed credentials: %s", raw)
			}
			if _, err := os.Stat(l.dir); !os.IsNotExist(err) {
				t.Fatal("private sign-in directory retained")
			}
		})
	}
}

func TestNativeSubscriptionCatalogAndSignOut(t *testing.T) {
	pi := nativePi(t)
	agent := t.TempDir()
	expires := strconv.FormatInt(time.Now().Add(24*time.Hour).UnixMilli(), 10)
	writeFile(t, filepath.Join(agent, "auth.json"), `{"openai-codex":{"type":"oauth","access":"fake","refresh":"fake","expires":`+expires+`,"accountId":"acct"}}`)
	models, err := SubscriptionCatalog(context.Background(), pi, agent, "openai-codex")
	if err != nil || len(models) == 0 {
		t.Fatalf("catalog %v %v", models, err)
	}
	for _, m := range models {
		if m.ID == "" || m.ContextWindow <= 0 || len(m.SupportedThinking()) == 0 {
			t.Fatalf("incomplete model %+v", m)
		}
	}
	if err := SubscriptionSignOut(context.Background(), pi, agent, "openai-codex"); err != nil {
		t.Fatal(err)
	}
	if SubscriptionAccounts(agent)["openai-codex"] {
		t.Fatal("credential kept after sign-out")
	}
	if st, err := os.Lstat(filepath.Join(agent, "auth.json")); err != nil || !st.Mode().IsRegular() {
		t.Fatal("central credential store replaced")
	}
}

func TestConcurrentSubscriptionSavesKeepEveryProvider(t *testing.T) {
	dir := t.TempDir()
	done := make(chan error, len(SubscriptionProviders))
	for _, id := range SubscriptionProviders {
		go func(id string) {
			done <- SaveSubscriptionModels(dir, id, []ModelSpec{{ID: id + "-model", Reasoning: true}})
		}(id)
	}
	for range SubscriptionProviders {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	saved, err := SubscriptionModels(dir)
	if err != nil || len(saved) != len(SubscriptionProviders) {
		t.Fatalf("lost concurrent saves: %v %v", saved, err)
	}
}

// A Pi that never reads stdin must not wedge State, Cancel or the timeout.
func TestSignInInputNeverBlocksCancel(t *testing.T) {
	if !SubscriptionSignInSupported {
		t.Skip("no pseudo-terminal on this platform")
	}
	fake := filepath.Join(t.TempDir(), "pi")
	// Raw mode like Pi's readline: a full input queue blocks the writer.
	writeFile(t, fake, "#!/bin/sh\nstty raw -echo\nprintf 'Paste the code: '\nexec sleep 60\n")
	if err := os.Chmod(fake, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := StartOAuthLogin(fake, t.TempDir(), "anthropic", false)
	if err != nil {
		t.Fatal(err)
	}
	waitLogin(t, l, func(s OAuthLoginState) bool { return s.Prompt != "" })
	chunk := strings.Repeat("x", 8000)
	blocked := false
	for i := 0; i < 64 && !blocked; i++ {
		start := time.Now()
		err := l.Submit(chunk)
		if err != nil && strings.Contains(err.Error(), "not reading") {
			blocked = true
		} else if err != nil {
			t.Fatal(err)
		}
		if time.Since(start) > 7*time.Second {
			t.Fatal("Submit exceeded its write timeout")
		}
	}
	if !blocked {
		t.Skip("pseudo-terminal input queue never filled")
	}
	stateDone := make(chan struct{})
	go func() { l.State(); close(stateDone) }()
	select {
	case <-stateDone:
	case <-time.After(time.Second):
		t.Fatal("State blocked behind a stuck input write")
	}
	l.Cancel()
	select {
	case <-l.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("Cancel could not stop a Pi that ignores input")
	}
	if st := l.State(); st.Status != "cancelled" || strings.Contains(strings.Join(st.Lines, ""), chunk) {
		t.Fatalf("after cancel %+v", st.Status)
	}
}
