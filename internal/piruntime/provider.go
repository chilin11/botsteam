package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
	API        string      `json:"api"`
	BaseURL    string      `json:"baseUrl"`
	APIKey     string      `json:"apiKey"`
	Models     []ModelSpec `json:"models,omitempty"`
	AuthHeader *bool       `json:"authHeader,omitempty"`
	raw        map[string]json.RawMessage
}
type ModelSpec struct {
	ID               string             `json:"id"`
	Name             string             `json:"name,omitempty"`
	Reasoning        bool               `json:"reasoning,omitempty"`
	ContextWindow    int                `json:"contextWindow,omitempty"`
	MaxTokens        int                `json:"maxTokens,omitempty"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
	raw              map[string]json.RawMessage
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
	for k, v := range m {
		n[k] = v
	}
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
	if err != nil {
		return err
	}
	*p = ProviderConfig{raw: m}
	_ = json.Unmarshal(m["api"], &p.API)
	_ = json.Unmarshal(m["baseUrl"], &p.BaseURL)
	_ = json.Unmarshal(m["apiKey"], &p.APIKey)
	_ = json.Unmarshal(m["authHeader"], &p.AuthHeader)
	if v, ok := m["models"]; ok {
		if json.Unmarshal(v, &p.Models) != nil {
			return errors.New("invalid Pi model list")
		}
	}
	return nil
}
func (p ProviderConfig) MarshalJSON() ([]byte, error) {
	m := copyObject(p.raw)
	putString(m, "api", p.API)
	putString(m, "baseUrl", p.BaseURL)
	putString(m, "apiKey", p.APIKey)
	if p.AuthHeader != nil {
		m["authHeader"], _ = json.Marshal(*p.AuthHeader)
	}
	if p.Models != nil {
		b, err := json.Marshal(p.Models)
		if err != nil {
			return nil, err
		}
		m["models"] = b
	}
	return json.Marshal(m)
}
func (m *ModelSpec) UnmarshalJSON(b []byte) error {
	raw, err := object(b)
	if err != nil {
		return err
	}
	*m = ModelSpec{raw: raw, Reasoning: true}
	_ = json.Unmarshal(raw["id"], &m.ID)
	_ = json.Unmarshal(raw["name"], &m.Name)
	_ = json.Unmarshal(raw["reasoning"], &m.Reasoning)
	if raw["contextWindow"] != nil && json.Unmarshal(raw["contextWindow"], &m.ContextWindow) != nil {
		return errors.New("contextWindow must be an integer")
	}
	if raw["maxTokens"] != nil && json.Unmarshal(raw["maxTokens"], &m.MaxTokens) != nil {
		return errors.New("maxTokens must be an integer")
	}
	if raw["thinkingLevelMap"] != nil && json.Unmarshal(raw["thinkingLevelMap"], &m.ThinkingLevelMap) != nil {
		return errors.New("invalid thinkingLevelMap")
	}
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
	if m.ContextWindow != 0 {
		raw["contextWindow"], _ = json.Marshal(m.ContextWindow)
	}
	if m.MaxTokens != 0 {
		raw["maxTokens"], _ = json.Marshal(m.MaxTokens)
	}
	if m.ThinkingLevelMap != nil {
		raw["thinkingLevelMap"], _ = json.Marshal(m.ThinkingLevelMap)
	}
	return json.Marshal(raw)
}
func (m *ModelsFile) UnmarshalJSON(b []byte) error {
	raw, err := object(b)
	if err != nil {
		return err
	}
	*m = ModelsFile{raw: raw}
	if p, ok := raw["providers"]; ok {
		if json.Unmarshal(p, &m.Providers) != nil {
			return errors.New("invalid Pi providers")
		}
	}
	return nil
}
func (m ModelsFile) MarshalJSON() ([]byte, error) {
	raw := copyObject(m.raw)
	if m.Providers != nil {
		b, err := json.Marshal(m.Providers)
		if err != nil {
			return nil, err
		}
		raw["providers"] = b
	}
	return json.Marshal(raw)
}

func readBounded(path string, max int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("Pi configuration is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, errors.New("read Pi configuration failed")
	}
	if len(b) > max {
		return nil, errors.New("Pi configuration exceeds size limit")
	}
	return b, nil
}

// ImportProviders is an explicit operation. sourcePath is models.json or its
// directory. It copies models and sibling settings, not auth.json; nothing in
// NewClient/Start calls it. Unknown auth modes are preserved without discovery.
// Discovery failures are errors and leave the target files unchanged.
func ImportProviders(sourcePath, targetAgentDir string) error {
	if sourcePath == "" || targetAgentDir == "" {
		return errors.New("provider source and target directory are required")
	}
	st, err := os.Stat(sourcePath)
	if err != nil {
		return errors.New("provider source is unavailable")
	}
	if st.IsDir() {
		sourcePath = filepath.Join(sourcePath, "models.json")
	}
	b, err := readBounded(sourcePath, maxConfigBytes)
	if err != nil {
		return errors.New("read provider source failed or size limit exceeded")
	}
	var mf ModelsFile
	if json.Unmarshal(b, &mf) != nil || len(mf.Providers) == 0 {
		return errors.New("provider source has no valid providers")
	}
	settings, err := readBounded(filepath.Join(filepath.Dir(sourcePath), "settings.json"), maxConfigBytes)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("read source settings failed")
	}
	if settings != nil {
		if _, err := object(settings); err != nil {
			return errors.New("invalid source settings")
		}
	}
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	keys := make([]string, 0, len(mf.Providers))
	for name := range mf.Providers {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		p := mf.Providers[name]
		if len(p.Models) != 0 {
			continue
		}
		key, safe := discoveryKey(p)
		if !safe || p.BaseURL == "" {
			continue
		}
		models, err := discoverModels(client, p.BaseURL, key)
		if err != nil {
			return err
		}
		p.Models = models
		mf.Providers[name] = p
	}
	out, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return errors.New("encode imported providers failed")
	}
	if len(out) > maxConfigBytes {
		return errors.New("imported providers exceed size limit")
	}
	if err := os.MkdirAll(targetAgentDir, 0700); err != nil {
		return errors.New("create target agent directory failed")
	}
	if err := atomicPrivateWrite(filepath.Join(targetAgentDir, "models.json"), out); err != nil {
		return err
	}
	if settings != nil {
		return atomicPrivateWrite(filepath.Join(targetAgentDir, "settings.json"), settings)
	}
	return nil
}

var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func discoveryKey(p ProviderConfig) (string, bool) {
	if p.API != "openai-completions" && p.API != "openai-responses" {
		return "", false
	}
	// Custom headers/auth adapters may not use bearer auth. Do not guess, resolve
	// shell commands, or replace these configurations with invented model data.
	for _, k := range []string{"headers", "auth", "oauth", "authHeader", "authorization"} {
		if _, ok := p.raw[k]; ok {
			return "", false
		}
	}
	key := p.APIKey
	if envName.MatchString(key) {
		// Pi resolves a config string as an environment variable name first.
		// Missing env-looking references are NOT sent as literal credentials.
		var ok bool
		key, ok = os.LookupEnv(key)
		if !ok {
			return "", false
		}
	}
	if key == "" || strings.ContainsAny(key, "!$`{}\\\"' \t\r\n") {
		return "", false
	}
	for _, r := range key {
		if r < 33 || r > 126 {
			return "", false
		}
	}
	return key, true
}

func discoverModels(client *http.Client, base, key string) ([]ModelSpec, error) {
	return discoverModelsForAPI(context.Background(), client, "openai-completions", base, key)
}

func atomicPrivateWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pi-import-*")
	if err != nil {
		return errors.New("create private provider import file failed")
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	defer f.Close()
	if err := f.Chmod(0600); err != nil {
		return errors.New("secure provider import file failed")
	}
	if _, err := f.Write(data); err != nil {
		return errors.New("write provider import failed")
	}
	if err := f.Sync(); err != nil {
		return errors.New("sync provider import failed")
	}
	if err := f.Close(); err != nil {
		return errors.New("close provider import failed")
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.New("replace provider import file failed")
	}
	return nil
}

// ListModels performs local-only enumeration, retaining provider/model pairs.
// Its output is sorted by provider then model ID; no credentials are resolved.
func ListModels(agentDir string) ([]ModelInfo, error) {
	if agentDir == "" {
		return nil, errors.New("agent directory is required")
	}
	// A subscription-only setup has no models.json; that is not an error.
	b, err := readBounded(filepath.Join(agentDir, "models.json"), maxConfigBytes)
	if os.IsNotExist(err) {
		b, err = []byte(`{"providers":{}}`), nil
	}
	if err != nil {
		return nil, errors.New("read agent models failed")
	}
	var mf ModelsFile
	if json.Unmarshal(b, &mf) != nil {
		return nil, errors.New("invalid agent models")
	}
	ApplyCatalogDefaults(&mf)
	models := subscriptionModelInfos(agentDir, mf.Providers)
	for provider, p := range mf.Providers {
		for _, m := range p.Models {
			if m.ID == "" {
				continue
			}
			info := ModelInfo{ID: m.ID, Name: m.Name, Provider: provider, Reasoning: m.Reasoning}
			info.ContextWindow, info.MaxTokens = m.EffectiveCapacity()
			info.ThinkingLevelMap = m.ThinkingLevelMap
			info.DefaultThinkingLevel = m.DefaultThinking()
			info.SupportedThinkingLevels = m.SupportedThinking()
			models = append(models, info)
		}
	}
	sort.SliceStable(models, func(i, j int) bool {
		if models[i].Provider != models[j].Provider {
			return models[i].Provider < models[j].Provider
		}
		return models[i].ID < models[j].ID
	})
	return models, nil
}

// DefaultModel honors a complete defaultProvider/defaultModel pair only when
// present in models.json. Otherwise the first sorted provider/model pair wins.
func DefaultModel(agentDir string) (ModelInfo, error) {
	models, err := ListModels(agentDir)
	if err != nil {
		return ModelInfo{}, err
	}
	if len(models) == 0 {
		return ModelInfo{}, errors.New("no configured models")
	}
	b, err := readBounded(filepath.Join(agentDir, "settings.json"), maxConfigBytes)
	if err != nil && !os.IsNotExist(err) {
		return ModelInfo{}, errors.New("read agent settings failed")
	}
	var settings struct {
		Provider string `json:"defaultProvider"`
		Model    string `json:"defaultModel"`
	}
	if b != nil && json.Unmarshal(b, &settings) != nil {
		return ModelInfo{}, errors.New("invalid agent settings")
	}
	for _, m := range models {
		if m.Provider == settings.Provider && m.ID == settings.Model {
			return m, nil
		}
	}
	return models[0], nil
}

// SyncPIDesktopProviders is retained only as an explicit legacy import API.
// Production clients never call it implicitly. Tests must set HOME to a fixture.
func SyncPIDesktopProviders(targetAgentDir string) (string, []string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, errors.New("resolve provider import home failed")
	}
	if err := ImportProviders(filepath.Join(home, ".pi/agent/models.json"), targetAgentDir); err != nil {
		return "", nil, err
	}
	models, err := ListModels(targetAgentDir)
	if err != nil {
		return "", nil, err
	}
	if len(models) == 0 {
		return "", nil, errors.New("no configured or safely discovered models")
	}
	primary, err := DefaultModel(targetAgentDir)
	if err != nil {
		return "", nil, err
	}
	ids := []string{primary.ID}
	for _, m := range models {
		if m.Provider == primary.Provider && m.ID == primary.ID {
			continue
		}
		ids = append(ids, m.ID)
	}
	return primary.Provider, ids, nil
}

// ReadModelsFile reads models.json from agentDir.
func ReadModelsFile(agentDir string) (ModelsFile, error) {
	if agentDir == "" {
		return ModelsFile{}, errors.New("agent directory is required")
	}
	path := filepath.Join(agentDir, "models.json")
	b, err := readBounded(path, maxConfigBytes)
	if os.IsNotExist(err) {
		return ModelsFile{Providers: make(map[string]ProviderConfig)}, nil
	}
	if err != nil {
		return ModelsFile{}, err
	}
	var mf ModelsFile
	if err := json.Unmarshal(b, &mf); err != nil {
		return ModelsFile{}, errors.New("invalid models.json")
	}
	if mf.Providers == nil {
		mf.Providers = make(map[string]ProviderConfig)
	}
	return mf, nil
}

// WriteModelsFile atomically updates models.json in agentDir.
func WriteModelsFile(agentDir string, mf ModelsFile) error {
	if agentDir == "" {
		return errors.New("agent directory is required")
	}
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return errors.New("create agent directory failed")
	}
	out, err := json.MarshalIndent(mf, "", "  ")
	if err != nil {
		return errors.New("encode models file failed")
	}
	return atomicPrivateWrite(filepath.Join(agentDir, "models.json"), out)
}

// ProbeModels connects to a provider endpoint and queries its /models list.
func ProbeModels(ctx context.Context, apiType, baseURL, apiKey string) ([]ModelSpec, error) {
	if baseURL == "" {
		return nil, errors.New("baseUrl is required")
	}
	if apiType == "" {
		apiType = "openai-completions"
	}
	return ProbeModelsWithAuth(ctx, apiType, baseURL, apiKey, false)
}
