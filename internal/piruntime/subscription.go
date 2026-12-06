package piruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"botsteam/internal/process"
)

// Subscription (OAuth) sign-in uses the bundled Pi's own login flows. Pi keeps
// the tokens in <agentDir>/auth.json and refreshes them itself under a
// proper-lockfile lock that resolves symlinks; every Pi process BotsTeam
// starts therefore links that one file instead of copying it, so a refresh
// (which may rotate the refresh token) is never lost in a private snapshot.
// Enabled subscription models live in BotsTeam's own subscriptions.json; Pi's
// built-in provider definitions are never rewritten in models.json.

// SubscriptionProviders are the bundled Pi providers with subscription OAuth
// that BotsTeam offers, in display order.
var SubscriptionProviders = []string{"openai-codex", "anthropic", "github-copilot", "kimi-coding", "xai"}

// SubscriptionSignInSupported is false where no pseudo-terminal is available.
const SubscriptionSignInSupported = ptySupported

func IsSubscriptionProvider(id string) bool { return slices.Contains(SubscriptionProviders, id) }

const subscriptionsFile = "subscriptions.json"

type subscriptionFile struct {
	Providers map[string]struct {
		Models []ModelSpec `json:"models"`
	} `json:"providers"`
}

// SubscriptionModels returns the enabled models per subscription provider.
func SubscriptionModels(agentDir string) (map[string][]ModelSpec, error) {
	out := map[string][]ModelSpec{}
	raw, err := readBounded(filepath.Join(agentDir, subscriptionsFile), maxConfigBytes)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, errors.New("read subscription models failed")
	}
	var file subscriptionFile
	if json.Unmarshal(raw, &file) != nil {
		return nil, errors.New("invalid subscription models")
	}
	for id, entry := range file.Providers {
		if IsSubscriptionProvider(id) || WorkBuddyRegion(id) != "" {
			out[id] = entry.Models
		}
	}
	return out, nil
}

// subscriptionsMu serializes the read-modify-write of subscriptions.json; one
// backend process owns an agent directory.
var subscriptionsMu sync.Mutex

// SaveSubscriptionModels replaces one provider's enabled models.
func SaveSubscriptionModels(agentDir, provider string, models []ModelSpec) error {
	if !IsSubscriptionProvider(provider) && WorkBuddyRegion(provider) == "" {
		return errors.New("unknown subscription provider")
	}
	if err := ValidateModelSpecs(models); err != nil {
		return err
	}
	subscriptionsMu.Lock()
	defer subscriptionsMu.Unlock()
	all, err := SubscriptionModels(agentDir)
	if err != nil {
		return err
	}
	all[provider] = models
	file := map[string]any{}
	providers := map[string]any{}
	for id, list := range all {
		if list == nil {
			list = []ModelSpec{}
		}
		providers[id] = map[string]any{"models": list}
	}
	file["providers"] = providers
	out, err := json.MarshalIndent(file, "", "  ")
	if err != nil || len(out) > maxConfigBytes {
		return errors.New("encode subscription models failed")
	}
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return errors.New("create agent directory failed")
	}
	return atomicPrivateWrite(filepath.Join(agentDir, subscriptionsFile), out)
}

// SubscriptionAccounts reports which providers have a stored OAuth credential.
// Only credential types are read; token values never leave this function.
func SubscriptionAccounts(agentDir string) map[string]bool {
	out := map[string]bool{}
	raw, err := readBounded(filepath.Join(agentDir, "auth.json"), maxConfigBytes)
	if err != nil {
		return out
	}
	var creds map[string]struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &creds) != nil {
		return out
	}
	for id, cred := range creds {
		if cred.Type == "oauth" && IsSubscriptionProvider(id) {
			out[id] = true
		}
	}
	return out
}

// subscriptionModelInfos lists enabled models of signed-in subscriptions that
// no models.json provider shadows (a same-ID custom provider would otherwise
// receive the OAuth token at its own base URL).
func subscriptionModelInfos(agentDir string, custom map[string]ProviderConfig) []ModelInfo {
	enabled, err := SubscriptionModels(agentDir)
	if err != nil {
		return nil
	}
	accounts := SubscriptionAccounts(agentDir)
	var out []ModelInfo
	for provider, models := range enabled {
		if _, shadowed := custom[provider]; shadowed || !accounts[provider] {
			continue
		}
		for _, m := range models {
			info := ModelInfo{ID: m.ID, Name: m.Name, Provider: provider, Reasoning: m.Reasoning, ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens}
			info.ThinkingLevelMap = m.ThinkingLevelMap
			info.DefaultThinkingLevel = m.DefaultThinking()
			info.SupportedThinkingLevels = m.SupportedThinking()
			out = append(out, info)
		}
	}
	return out
}

// sharedAuthDir creates a throwaway Pi agent directory whose auth.json is a
// symlink to the central one, so whatever Pi writes there (login, refresh,
// logout) lands in BotsTeam's agent directory and nothing else does.
func sharedAuthDir(agentDir string) (string, error) {
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return "", errors.New("create agent directory failed")
	}
	central, err := filepath.Abs(filepath.Join(agentDir, "auth.json"))
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(central); os.IsNotExist(err) {
		f, err := os.OpenFile(central, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			_, err = f.WriteString("{}")
			err = errors.Join(err, f.Close())
		}
		if err != nil && !os.IsExist(err) {
			return "", errors.New("create credential store failed")
		}
	}
	dir, err := os.MkdirTemp("", "botsteam-pi-auth-")
	if err != nil {
		return "", errors.New("create private Pi directory failed")
	}
	if err := os.Symlink(central, filepath.Join(dir, "auth.json")); err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.New("link credential store failed")
	}
	return dir, nil
}

// piAuthEnv is the parent environment without BotsTeam/Pi overrides.
func piAuthEnv(dir string, extra map[string]string) []string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && !strings.HasPrefix(k, "BOTSTEAM_") && !strings.HasPrefix(k, "PI_") {
			env[k] = v
		}
	}
	env["PI_CODING_AGENT_DIR"], env["PI_TELEMETRY"], env["NO_COLOR"], env["TERM"] = dir, "0", "1", "dumb"
	for k, v := range extra {
		env[k] = v
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

// SubscriptionCatalog lists the bundled Pi models available to a signed-in
// subscription, via RPC get_available_models (offline: bundled catalog, which
// is also what Runs use). No prompt or model request is sent.
func SubscriptionCatalog(ctx context.Context, piPath, agentDir, provider string) ([]ModelSpec, error) {
	if !IsSubscriptionProvider(provider) {
		return nil, errors.New("unknown subscription provider")
	}
	dir, err := sharedAuthDir(agentDir)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.Command(piPath, "--mode", "rpc", "--no-session", "--no-extensions", "--no-mcp", "--no-skills", "--no-prompt-templates", "--no-themes", "--no-context-files")
	cmd.Dir = dir
	cmd.Env = piAuthEnv(dir, map[string]string{"PI_OFFLINE": "1"})
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.New("open Pi stdin failed")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.New("open Pi stdout failed")
	}
	supervisor, err := process.Start(cmd)
	if err != nil {
		return nil, errors.New("start Pi failed")
	}
	defer func() {
		stop, done := context.WithTimeout(context.Background(), 3*time.Second)
		_ = supervisor.Stop(stop)
		done()
	}()
	type result struct {
		models []ModelSpec
		err    error
	}
	found := make(chan result, 1)
	go func() {
		reader := bufio.NewReaderSize(io.LimitReader(stdout, 64<<20), 1<<20)
		for {
			line, err := reader.ReadBytes('\n')
			var msg struct {
				Type, Command, Error string
				Success              bool
				Data                 struct {
					Models []map[string]json.RawMessage `json:"models"`
				}
			}
			if json.Unmarshal(line, &msg) == nil && msg.Type == "response" && msg.Command == "get_available_models" {
				if !msg.Success {
					found <- result{err: errors.New("Pi could not list models: " + msg.Error)}
					return
				}
				found <- result{models: subscriptionSpecs(msg.Data.Models, provider)}
				return
			}
			if err != nil {
				found <- result{err: errors.New("Pi exited before listing models")}
				return
			}
		}
	}()
	if _, err := io.WriteString(stdin, `{"id":"botsteam-models","type":"get_available_models"}`+"\n"); err != nil {
		return nil, errors.New("query Pi models failed")
	}
	select {
	case r := <-found:
		return r.models, r.err
	case <-ctx.Done():
		return nil, errors.New("listing subscription models timed out")
	}
}

// subscriptionSpecs keeps the capability fields BotsTeam shows and validates;
// Pi still runs its own built-in definition of the model.
func subscriptionSpecs(models []map[string]json.RawMessage, provider string) []ModelSpec {
	out := []ModelSpec{}
	for _, m := range models {
		var p, kind string
		_ = json.Unmarshal(m["provider"], &p)
		_ = json.Unmarshal(m["type"], &kind)
		if p != provider || (kind != "" && kind != "chat") {
			continue
		}
		keep := map[string]json.RawMessage{}
		for _, k := range []string{"id", "name", "reasoning", "contextWindow", "maxTokens", "thinkingLevelMap", "input"} {
			if v, ok := m[k]; ok {
				keep[k] = v
			}
		}
		raw, _ := json.Marshal(keep)
		var spec ModelSpec
		if json.Unmarshal(raw, &spec) == nil && spec.ID != "" {
			out = append(out, spec)
		}
	}
	return out
}

// SubscriptionSignOut runs native `pi auth logout <provider>`, removing the
// stored OAuth credential. It does not revoke the grant at the provider.
func SubscriptionSignOut(ctx context.Context, piPath, agentDir, provider string) error {
	if !IsSubscriptionProvider(provider) {
		return errors.New("unknown subscription provider")
	}
	dir, err := sharedAuthDir(agentDir)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.Command(piPath, "auth", "logout", provider)
	cmd.Dir = dir
	cmd.Env = piAuthEnv(dir, map[string]string{"PI_OFFLINE": "1"})
	output := newSafeBuffer(16 * 1024)
	cmd.Stdout, cmd.Stderr = output, output
	supervisor, err := process.Start(cmd)
	if err != nil {
		return errors.New("start Pi failed")
	}
	select {
	case <-supervisor.Done():
	case <-ctx.Done():
		stop, done := context.WithTimeout(context.Background(), 3*time.Second)
		_ = supervisor.Stop(stop)
		done()
		return errors.New("sign-out timed out")
	}
	if supervisor.Wait() != nil {
		return errors.New("sign-out failed: " + lastLine(output.String()))
	}
	return nil
}

func lastLine(text string) string {
	last := ""
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			last = line
		}
	}
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300]) + "…"
	}
	return last
}
