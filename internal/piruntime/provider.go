package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const maxConfigBytes = 4 * 1024 * 1024
const maxDiscoveryBytes = 1024 * 1024

// The original object is retained so importing and editing known fields cannot
// erase new Pi fields, model capabilities, headers, cost, compat, or auth modes.
// APIKey remains a string for source compatibility; non-string auth references
// are retained in raw and are never interpreted as a literal bearer credential.
type ProviderConfig struct {
	API     string      `json:"api"`
	BaseURL string      `json:"baseUrl"`
	APIKey  string      `json:"apiKey"`
	Models  []ModelSpec `json:"models,omitempty"`
	raw     map[string]json.RawMessage
}
type ModelSpec struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	Reasoning bool   `json:"reasoning,omitempty"`
	raw       map[string]json.RawMessage
}
type ModelsFile struct {
	Providers map[string]ProviderConfig `json:"providers"`
	raw       map[string]json.RawMessage
}

func object(b []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil || m == nil {
		return nil, errors.New("invalid Pi configuration object")
	}
	return m, nil
}
func copyObject(m map[string]json.RawMessage) map[string]json.RawMessage {
	n := make(map[string]json.RawMessage, len(m))
	for k, v := range m { n[k] = v }
	return n
}
func putString(m map[string]json.RawMessage, k, v string) {
	// Preserve an unknown representation unless the caller explicitly supplies
	// a new string; otherwise update all ordinary string fields, including empty.
	var old string
	_, exists := m[k]
	if v != "" || (exists && json.Unmarshal(m[k], &old) == nil) {
		m[k], _ = json.Marshal(v)
	}
}
func (p *ProviderConfig) UnmarshalJSON(b []byte) error {
	m, err := object(b)
	if err != nil { return err }
	*p = ProviderConfig{raw: m}
	_ = json.Unmarshal(m["api"], &p.API)
	_ = json.Unmarshal(m["baseUrl"], &p.BaseURL)
	_ = json.Unmarshal(m["apiKey"], &p.APIKey)
	if v, ok := m["models"]; ok {
		if json.Unmarshal(v, &p.Models) != nil { return errors.New("invalid Pi model list") }
	}
	return nil
}
func (p ProviderConfig) MarshalJSON() ([]byte, error) {
	m := copyObject(p.raw)
	putString(m, "api", p.API)
	putString(m, "baseUrl", p.BaseURL)
	putString(m, "apiKey", p.APIKey)
	if p.Models != nil { b, err := json.Marshal(p.Models); if err != nil { return nil, err }; m["models"] = b }
	return json.Marshal(m)
}
func (m *ModelSpec) UnmarshalJSON(b []byte) error {
	raw, err := object(b)
	if err != nil { return err }
	*m = ModelSpec{raw: raw}
	_ = json.Unmarshal(raw["id"], &m.ID)
	_ = json.Unmarshal(raw["name"], &m.Name)
	_ = json.Unmarshal(raw["reasoning"], &m.Reasoning)
	return nil
}
func (m ModelSpec) MarshalJSON() ([]byte, error) {
	raw := copyObject(m.raw)
	putString(raw, "id", m.ID)
	putString(raw, "name", m.Name)
	var old bool
	if m.Reasoning || (raw["reasoning"] != nil && json.Unmarshal(raw["reasoning"], &old) == nil) {
		raw["reasoning"], _ = json.Marshal(m.Reasoning)
	}
	return json.Marshal(raw)
}
func (m *ModelsFile) UnmarshalJSON(b []byte) error {
	raw, err := object(b)
	if err != nil { return err }
	*m = ModelsFile{raw: raw}
	if p, ok := raw["providers"]; ok {
		if json.Unmarshal(p, &m.Providers) != nil { return errors.New("invalid Pi providers") }
	}
	return nil
}
func (m ModelsFile) MarshalJSON() ([]byte, error) {
	raw := copyObject(m.raw)
	if m.Providers != nil { b, err := json.Marshal(m.Providers); if err != nil { return nil, err }; raw["providers"] = b }
	return json.Marshal(raw)
}

func readBounded(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil { return nil, err }
	defer f.Close()
	st, err := f.Stat()
	if err != nil { return nil, err }
	if !st.Mode().IsRegular() { return nil, errors.New("Pi configuration is not a regular file") }
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil { return nil, errors.New("read Pi configuration failed") }
	if len(b) > max { return nil, errors.New("Pi configuration exceeds size limit") }
	return b, nil
}

// ImportProviders is an explicit operation. sourcePath is models.json or its
// directory. It copies models and sibling settings, not auth.json; nothing in
// NewClient/Start calls it. Unknown auth modes are preserved without discovery.
// Discovery failures are errors and leave the target files unchanged.
func ImportProviders(sourcePath, targetAgentDir string) error {
	if sourcePath == "" || targetAgentDir == "" { return errors.New("provider source and target directory are required") }
	st, err := os.Stat(sourcePath)
	if err != nil { return errors.New("provider source is unavailable") }
	if st.IsDir() { sourcePath = filepath.Join(sourcePath, "models.json") }
	b, err := readBounded(sourcePath, maxConfigBytes)
	if err != nil { return errors.New("read provider source failed or size limit exceeded") }
	var mf ModelsFile
	if json.Unmarshal(b, &mf) != nil || len(mf.Providers) == 0 { return errors.New("provider source has no valid providers") }
	settings, err := readBounded(filepath.Join(filepath.Dir(sourcePath), "settings.json"), maxConfigBytes)
	if err != nil && !os.IsNotExist(err) { return errors.New("read source settings failed") }
	if settings != nil {
		if _, err := object(settings); err != nil { return errors.New("invalid source settings") }
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	keys := make([]string, 0, len(mf.Providers))
	for name := range mf.Providers { keys = append(keys, name) }
	sort.Strings(keys)
	for _, name := range keys {
		p := mf.Providers[name]
		if len(p.Models) != 0 { continue }
		key, safe := discoveryKey(p)
		if !safe || p.BaseURL == "" { continue }
		models, err := discoverModels(client, p.BaseURL, key)
		if err != nil { return err }
		p.Models = models
		mf.Providers[name] = p
	}
	out, err := json.MarshalIndent(mf, "", "  ")
	if err != nil { return errors.New("encode imported providers failed") }
	if len(out) > maxConfigBytes { return errors.New("imported providers exceed size limit") }
	if err := os.MkdirAll(targetAgentDir, 0700); err != nil { return errors.New("create target agent directory failed") }
	if err := atomicPrivateWrite(filepath.Join(targetAgentDir, "models.json"), out); err != nil { return err }
	if settings != nil { return atomicPrivateWrite(filepath.Join(targetAgentDir, "settings.json"), settings) }
	return nil
}

var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func discoveryKey(p ProviderConfig) (string, bool) {
	if p.API != "openai-completions" && p.API != "openai-responses" { return "", false }
	// Custom headers/auth adapters may not use bearer auth. Do not guess, resolve
	// shell commands, or replace these configurations with invented model data.
	for _, k := range []string{"headers", "auth", "oauth", "authHeader", "authorization"} {
		if _, ok := p.raw[k]; ok { return "", false }
	}
	key := p.APIKey
	if envName.MatchString(key) {
		// Pi resolves a config string as an environment variable name first.
		// Missing env-looking references are NOT sent as literal credentials.
		var ok bool
		key, ok = os.LookupEnv(key)
		if !ok { return "", false }
	}
	if key == "" || strings.ContainsAny(key, "!$`{}\\\"' \t\r\n") { return "", false }
	for _, r := range key { if r < 33 || r > 126 { return "", false } }
	return key, true
}

func discoverModels(client *http.Client, base, key string) ([]ModelSpec, error) {
	return discoverModelsForAPI(context.Background(), client, "openai-completions", base, key)
}

func discoverModelsForAPI(parent context.Context, client *http.Client, apiType, base, key string) ([]ModelSpec, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("unsafe provider discovery URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/models"
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil { return nil, errors.New("create provider discovery request failed") }
	if apiType == "anthropic-messages" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil { _ = resp.Body.Close() }
		return nil, errors.New("provider model discovery request failed")
	}
	defer resp.Body.Close() // includes non-200, parse failures and over-limit bodies
	if resp.StatusCode != http.StatusOK { return nil, fmt.Errorf("provider model discovery HTTP status %d", resp.StatusCode) }
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBytes+1))
	if err != nil || len(body) > maxDiscoveryBytes { return nil, errors.New("provider discovery response read failed or size limit exceeded") }
	var data struct { Data []struct { ID string `json:"id"` } `json:"data"` }
	if json.Unmarshal(body, &data) != nil || len(data.Data) == 0 || len(data.Data) > 10000 { return nil, errors.New("invalid or empty provider discovery response") }
	ids := make(map[string]bool)
	var models []ModelSpec
	for _, m := range data.Data {
		if strings.TrimSpace(m.ID) == "" || len(m.ID) > 1024 { return nil, errors.New("invalid discovered model ID") }
		if !ids[m.ID] { models = append(models, ModelSpec{ID: m.ID, Name: m.ID}); ids[m.ID] = true }
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

func atomicPrivateWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pi-import-*")
	if err != nil { return errors.New("create private provider import file failed") }
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if err := f.Chmod(0600); err != nil { return errors.New("secure provider import file failed") }
	if _, err := f.Write(data); err != nil { return errors.New("write provider import failed") }
	if err := f.Sync(); err != nil { return errors.New("sync provider import failed") }
	if err := f.Close(); err != nil { return errors.New("close provider import failed") }
	if err := os.Rename(tmp, path); err != nil { return errors.New("replace provider import file failed") }
	return nil
}

// ListModels performs local-only enumeration, retaining provider/model pairs.
// Its output is sorted by provider then model ID; no credentials are resolved.
func ListModels(agentDir string) ([]ModelInfo, error) {
	if agentDir == "" { return nil, errors.New("agent directory is required") }
	b, err := readBounded(filepath.Join(agentDir, "models.json"), maxConfigBytes)
	if err != nil { return nil, errors.New("read agent models failed") }
	var mf ModelsFile
	if json.Unmarshal(b, &mf) != nil { return nil, errors.New("invalid agent models") }
	var models []ModelInfo
	for provider, p := range mf.Providers {
		for _, m := range p.Models {
			if m.ID == "" { continue }
			info := ModelInfo{ID: m.ID, Name: m.Name, Provider: provider, Reasoning: m.Reasoning}
			_ = json.Unmarshal(m.raw["contextWindow"], &info.ContextWindow)
			_ = json.Unmarshal(m.raw["maxTokens"], &info.MaxTokens)
			models = append(models, info)
		}
	}
	sort.SliceStable(models, func(i, j int) bool {
		if models[i].Provider != models[j].Provider { return models[i].Provider < models[j].Provider }
		return models[i].ID < models[j].ID
	})
	return models, nil
}

// DefaultModel honors a complete defaultProvider/defaultModel pair only when
// present in models.json. Otherwise the first sorted provider/model pair wins.
func DefaultModel(agentDir string) (ModelInfo, error) {
	models, err := ListModels(agentDir)
	if err != nil { return ModelInfo{}, err }
	if len(models) == 0 { return ModelInfo{}, errors.New("no configured models") }
	b, err := readBounded(filepath.Join(agentDir, "settings.json"), maxConfigBytes)
	if err != nil && !os.IsNotExist(err) { return ModelInfo{}, errors.New("read agent settings failed") }
	var settings struct { Provider string `json:"defaultProvider"`; Model string `json:"defaultModel"` }
	if b != nil && json.Unmarshal(b, &settings) != nil { return ModelInfo{}, errors.New("invalid agent settings") }
	for _, m := range models {
		if m.Provider == settings.Provider && m.ID == settings.Model { return m, nil }
	}
	return models[0], nil
}

// SyncPIDesktopProviders is retained only as an explicit legacy import API.
// Production clients never call it implicitly. Tests must set HOME to a fixture.
func SyncPIDesktopProviders(targetAgentDir string) (string, []string, error) {
	home, err := os.UserHomeDir()
	if err != nil { return "", nil, errors.New("resolve provider import home failed") }
	if err := ImportProviders(filepath.Join(home, ".pi/agent/models.json"), targetAgentDir); err != nil { return "", nil, err }
	models, err := ListModels(targetAgentDir)
	if err != nil { return "", nil, err }
	if len(models) == 0 { return "", nil, errors.New("no configured or safely discovered models") }
	primary, err := DefaultModel(targetAgentDir)
	if err != nil { return "", nil, err }
	ids := []string{primary.ID}
	for _, m := range models {
		if m.Provider == primary.Provider && m.ID == primary.ID { continue }
		ids = append(ids, m.ID)
	}
	return primary.Provider, ids, nil
}

// ReadModelsFile reads models.json from agentDir.
func ReadModelsFile(agentDir string) (ModelsFile, error) {
	if agentDir == "" { return ModelsFile{}, errors.New("agent directory is required") }
	path := filepath.Join(agentDir, "models.json")
	b, err := readBounded(path, maxConfigBytes)
	if os.IsNotExist(err) {
		return ModelsFile{Providers: make(map[string]ProviderConfig)}, nil
	}
	if err != nil { return ModelsFile{}, err }
	var mf ModelsFile
	if err := json.Unmarshal(b, &mf); err != nil { return ModelsFile{}, errors.New("invalid models.json") }
	if mf.Providers == nil { mf.Providers = make(map[string]ProviderConfig) }
	return mf, nil
}

// WriteModelsFile atomically updates models.json in agentDir.
func WriteModelsFile(agentDir string, mf ModelsFile) error {
	if agentDir == "" { return errors.New("agent directory is required") }
	if err := os.MkdirAll(agentDir, 0700); err != nil { return errors.New("create agent directory failed") }
	out, err := json.MarshalIndent(mf, "", "  ")
	if err != nil { return errors.New("encode models file failed") }
	return atomicPrivateWrite(filepath.Join(agentDir, "models.json"), out)
}

// ProbeModels connects to a provider endpoint and queries its /models list.
func ProbeModels(ctx context.Context, apiType, baseURL, apiKey string) ([]ModelSpec, error) {
	if baseURL == "" { return nil, errors.New("baseUrl is required") }
	if apiType == "" { apiType = "openai-completions" }
	if apiType != "openai-completions" && apiType != "openai-responses" && apiType != "anthropic-messages" {
		return nil, errors.New("model discovery supports OpenAI-compatible and Anthropic Messages APIs; add model IDs manually for other protocols")
	}
	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return discoverModelsForAPI(ctx, client, apiType, baseURL, apiKey)
}
