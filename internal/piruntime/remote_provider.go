package piruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// RemoteProviderEnv carries the selected Provider credential to the remote Pi
// process only. The pinned extension reads and DELETES it at load, so tool
// subprocesses never inherit it, and substitutes it for RemoteProviderKey in
// outgoing provider headers. models.json holds only the nonsecret placeholder.
const (
	RemoteProviderEnv = "BTR_PROVIDER_API_KEY"
	RemoteProviderKey = "botsteam-remote-provider-key-placeholder"
)

// RemoteProviderSnapshot contains exactly one Provider and one model. Models is
// nonsecret models.json content; the credential, when any, is only in Env.
type RemoteProviderSnapshot struct {
	ProviderID string            `json:"provider_id"`
	ModelID    string            `json:"model_id"`
	API        string            `json:"api"`
	BaseURL    string            `json:"base_url"`
	HasSecret  bool              `json:"has_secret"`
	Models     json.RawMessage   `json:"-"`
	Env        map[string]string `json:"-"`
}

// ExportRemoteProvider never copies the AgentDir, auth.json, settings or other
// Providers. It rejects modes that cannot be represented without leaking
// unrelated local state: OAuth/auth stores, custom header secrets, command or
// file references, and loopback endpoints that the remote host cannot reach.
func ExportRemoteProvider(agentDir, providerID, modelID string) (RemoteProviderSnapshot, error) {
	out := RemoteProviderSnapshot{ProviderID: providerID, ModelID: modelID}
	if providerID == "" || modelID == "" {
		return out, errors.New("remote Run requires an explicit Provider and model")
	}
	mf, err := ReadModelsFile(agentDir)
	if err != nil {
		return out, errors.New("Provider configuration unavailable")
	}
	ApplyCatalogDefaults(&mf)
	p, ok := mf.Providers[providerID]
	if !ok {
		return out, fmt.Errorf("Provider %q is not a configured models.json Provider; built-in/OAuth/auth-store Providers are not exported to SSH hosts", providerID)
	}
	for _, key := range []string{"auth", "oauth", "headers", "authorization", "apiKeyCommand", "apiKeyFile"} {
		if _, exists := p.raw[key]; exists {
			return out, fmt.Errorf("Provider %q uses %s, which cannot be exported to an SSH host without copying local secrets or executing commands", providerID, key)
		}
	}
	if p.raw["apiKey"] != nil {
		var literal string
		if json.Unmarshal(p.raw["apiKey"], &literal) != nil {
			return out, fmt.Errorf("Provider %q uses a non-string credential reference; not exportable", providerID)
		}
	}
	endpoint, err := url.Parse(p.BaseURL)
	if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Host == "" || endpoint.User != nil {
		return out, fmt.Errorf("Provider %q needs an explicit http(s) baseUrl reachable from the SSH host", providerID)
	}
	host := strings.ToLower(endpoint.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return out, fmt.Errorf("Provider %q points at this computer (%s); the SSH host cannot reach it and no tunnel is created", providerID, host)
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast()) {
		return out, fmt.Errorf("Provider %q points at a local-only address (%s); not reachable from the SSH host", providerID, host)
	}
	var model *ModelSpec
	for i := range p.Models {
		if p.Models[i].ID == modelID {
			m := p.Models[i]
			m.ContextWindow, m.MaxTokens = m.EffectiveCapacity()
			model = &m
			break
		}
	}
	if model == nil {
		return out, fmt.Errorf("model %q is not listed for Provider %q; add it in Provider settings first", modelID, providerID)
	}
	key := p.APIKey
	switch {
	case key == "":
	case strings.HasPrefix(key, "!"):
		return out, fmt.Errorf("Provider %q resolves its key by running a command; not exported to SSH hosts", providerID)
	case envName.MatchString(strings.Trim(strings.TrimPrefix(key, "$"), "{}")) && (envName.MatchString(key) || strings.HasPrefix(key, "$")):
		key = strings.Trim(strings.TrimPrefix(key, "$"), "{}")
		value, present := os.LookupEnv(key)
		if !present || value == "" {
			return out, fmt.Errorf("Provider %q references environment variable %s, which is not set for BotsTeam", providerID, key)
		}
		key = value
	}
	if strings.ContainsAny(key, "\x00\r\n") || len(key) > 16*1024 {
		return out, fmt.Errorf("Provider %q credential is not exportable", providerID)
	}
	selected := p
	selected.raw = copyObject(p.raw)
	selected.Models = []ModelSpec{*model}
	selected.APIKey = ""
	delete(selected.raw, "apiKey")
	out.Env = map[string]string{}
	if key != "" {
		selected.APIKey = RemoteProviderKey // nonsecret; replaced in request headers only
		out.Env[RemoteProviderEnv] = key
		out.HasSecret = true
	}
	raw, err := json.Marshal(ModelsFile{Providers: map[string]ProviderConfig{providerID: selected}})
	if err != nil || len(raw) > 128*1024 {
		return out, errors.New("Provider snapshot exceeds the remote bound")
	}
	out.Models, out.API, out.BaseURL = raw, p.API, endpoint.Scheme+"://"+endpoint.Host+strings.TrimRight(endpoint.EscapedPath(), "/")
	return out, nil
}
