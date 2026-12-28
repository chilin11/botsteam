// Package modelcatalog resolves published capacities from an offline models.dev
// snapshot. It never discovers account models, reads credentials or enables IDs.
package modelcatalog

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const SourceURL = "https://models.dev/api.json"
const maxBytes = 16 << 20

//go:embed models.dev.json.gz
var bundled []byte

// Defaults are automatic metadata, never a user override. Missing fields mean
// unknown, not a guessed model-family capacity.
type Defaults struct {
	ContextWindow int `json:"contextWindow,omitempty"`
	MaxTokens     int `json:"maxTokens,omitempty"`
	// Input is ["text","image"] only when every matching source publishes image
	// input; Pi drops images for models without it. Absent means unknown.
	Input     []string `json:"input,omitempty"`
	Source    string   `json:"source,omitempty"`
	Providers []string `json:"providers,omitempty"`
}
type Status struct {
	Source      string `json:"source"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Providers   int    `json:"providers"`
	Models      int    `json:"models"`
	RefreshedAt string `json:"refreshedAt,omitempty"`
}
type record struct {
	provider        string
	context, output int
	image           bool
	hints           Hints
}

// Hints help the provider editor pre-select sensible models. They are never
// written into model configuration and never decide runtime capabilities.
type Hints struct {
	Released   string          `json:"released,omitempty"`
	ToolCall   bool            `json:"toolCall"`
	Reasoning  bool            `json:"reasoning"`
	Family     string          `json:"family,omitempty"`
	Deprecated bool            `json:"deprecated,omitempty"`
	TextOutput bool            `json:"textOutput"`
	Price      *ReferencePrice `json:"price,omitempty"`
}
type ReferencePrice struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

func referencePrice(raw json.RawMessage) *ReferencePrice {
	var p struct{ Input, Output *float64 }
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p.Input == nil || p.Output == nil || *p.Input < 0 || *p.Output < 0 || *p.Input > 1e6 || *p.Output > 1e6 {
		return nil
	}
	return &ReferencePrice{Input: *p.Input, Output: *p.Output}
}

type provider struct{ api string }
type snapshot struct {
	providers map[string]provider
	models    map[string][]record
	status    Status
}
type Manager struct {
	mu        sync.RWMutex
	refreshMu sync.Mutex
	current   *snapshot
	client    *http.Client
}

var defaultOnce sync.Once
var defaultManager *Manager

func Default() *Manager {
	defaultOnce.Do(func() {
		r, err := gzip.NewReader(bytes.NewReader(bundled))
		if err != nil {
			panic("invalid bundled model catalog")
		}
		b, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
		_ = r.Close()
		if err != nil {
			panic("unreadable bundled model catalog")
		}
		s, err := parse(b)
		if err != nil {
			panic("invalid bundled model metadata")
		}
		s.status.Source = "bundled"
		defaultManager = &Manager{current: s, client: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	})
	return defaultManager
}
func parse(b []byte) (*snapshot, error) {
	if len(b) > maxBytes {
		return nil, errors.New("model catalog exceeds size limit")
	}
	var raw map[string]struct {
		API    string `json:"api"`
		Models map[string]struct {
			ID    string `json:"id"`
			Limit struct {
				Context int `json:"context"`
				Output  int `json:"output"`
			} `json:"limit"`
			Modalities struct {
				Input  []string `json:"input"`
				Output []string `json:"output"`
			} `json:"modalities"`
			ReleaseDate string          `json:"release_date"`
			Cost        json.RawMessage `json:"cost"`
			ToolCall    bool            `json:"tool_call"`
			Reasoning   bool            `json:"reasoning"`
			Family      string          `json:"family"`
			Status      string          `json:"status"`
		} `json:"models"`
	}
	if json.Unmarshal(b, &raw) != nil || len(raw) == 0 || len(raw) > 5000 {
		return nil, errors.New("invalid model catalog")
	}
	s := &snapshot{providers: map[string]provider{}, models: map[string][]record{}}
	for id, p := range raw {
		if id == "" || len(id) > 256 {
			return nil, errors.New("invalid catalog provider")
		}
		s.providers[id] = provider{api: p.API}
		for key, m := range p.Models {
			if m.ID == "" {
				m.ID = key
			}
			if len(m.ID) > 1024 {
				return nil, errors.New("invalid catalog model")
			}
			c, o := m.Limit.Context, m.Limit.Output
			if c < 0 || o < 0 || c > 1000000000 || o > 1000000000 || (c > 0 && o > c) {
				continue
			}
			if c == 0 && o == 0 {
				continue
			}
			image := false
			for _, kind := range m.Modalities.Input {
				image = image || kind == "image"
			}
			text := len(m.Modalities.Output) == 0
			for _, kind := range m.Modalities.Output {
				text = text || kind == "text"
			}
			hints := Hints{Released: bounded(m.ReleaseDate, 32), ToolCall: m.ToolCall, Reasoning: m.Reasoning, Family: bounded(m.Family, 128), Deprecated: m.Status == "deprecated", TextOutput: text}
			hints.Price = referencePrice(m.Cost)
			s.models[strings.ToLower(m.ID)] = append(s.models[strings.ToLower(m.ID)], record{id, c, o, image, hints})
			s.status.Models++
			if s.status.Models > 100000 {
				return nil, errors.New("too many catalog models")
			}
		}
	}
	if s.status.Models == 0 {
		return nil, errors.New("catalog contains no model capacities")
	}
	h := sha256.Sum256(b)
	s.status.SHA256 = hex.EncodeToString(h[:])
	s.status.URL = SourceURL
	s.status.Providers = len(raw)
	return s, nil
}

// Publisher identities, not model names or capacity profiles. Most endpoints
// come directly from the dataset; these SDK-owned providers omit their API URL.
var officialAPIs = map[string]string{
	"openai": "https://api.openai.com/v1", "anthropic": "https://api.anthropic.com/v1",
	"google": "https://generativelanguage.googleapis.com/v1beta", "xai": "https://api.x.ai/v1",
	"mistral": "https://api.mistral.ai/v1", "cohere": "https://api.cohere.com/v2",
}
var publishers = map[string]bool{
	"openai": true, "anthropic": true, "google": true, "xai": true, "mistral": true, "cohere": true,
	"deepseek": true, "moonshotai": true, "zai": true, "alibaba": true, "minimax": true,
	"nvidia": true, "perplexity": true, "inception": true, "cerebras": true,
}

func apiMatch(base, api string) int {
	a, e := url.Parse(base)
	b, f := url.Parse(api)
	if e != nil || f != nil || a.Host == "" || b.Host == "" || !strings.EqualFold(a.Host, b.Host) || !strings.EqualFold(a.Scheme, b.Scheme) {
		return 0
	}
	p, q := strings.TrimRight(a.Path, "/"), strings.TrimRight(b.Path, "/")
	if p == q || strings.HasPrefix(p, q+"/") || strings.HasPrefix(q, p+"/") {
		return len(q) + 1
	}
	return 0
}

// View freezes one immutable generation for a whole model view or new Run.
type View struct{ current *snapshot }

func (m *Manager) View() View { m.mu.RLock(); defer m.mu.RUnlock(); return View{m.current} }
func (v View) Lookup(providerID, baseURL, modelID string) Defaults {
	candidates := v.candidates(providerID, baseURL, modelID)
	if len(candidates) == 0 {
		return Defaults{}
	}
	d := Defaults{ContextWindow: candidates[0].context, MaxTokens: candidates[0].output, Source: "models.dev"}
	image := true
	for _, r := range candidates {
		// Per-field agreement only. Do not select an arbitrary reseller limit.
		if d.ContextWindow != r.context {
			d.ContextWindow = 0
		}
		if d.MaxTokens != r.output {
			d.MaxTokens = 0
		}
		image = image && r.image
		d.Providers = append(d.Providers, r.provider)
	}
	if image {
		d.Input = []string{"text", "image"}
	}
	if d.ContextWindow == 0 && d.MaxTokens == 0 && d.Input == nil {
		return Defaults{}
	}
	sort.Strings(d.Providers)
	return d
}

// Hints returns selection hints for one model with the same provider matching
// as Lookup. Boolean capabilities need every matching source to agree.
func (v View) Hints(providerID, baseURL, modelID string) (Hints, bool) {
	candidates := v.candidates(providerID, baseURL, modelID)
	if len(candidates) == 0 {
		return Hints{}, false
	}
	h := candidates[0].hints
	// A relay can inherit publisher capabilities, never its pricing.
	id := candidates[0].provider
	api := v.current.providers[id].api
	if api == "" {
		api = officialAPIs[id]
	}
	if h.Price != nil && len(candidates) == 1 && api != "" && strings.TrimRight(baseURL, "/") == strings.TrimRight(api, "/") {
		price := *h.Price
		h.Price = &price
	} else {
		h.Price = nil
	}
	for _, r := range candidates[1:] {
		h.ToolCall = h.ToolCall && r.hints.ToolCall
		h.Reasoning = h.Reasoning && r.hints.Reasoning
		h.TextOutput = h.TextOutput && r.hints.TextOutput
		h.Deprecated = h.Deprecated && r.hints.Deprecated
		if r.hints.Released > h.Released {
			h.Released = r.hints.Released
		}
		if h.Family == "" {
			h.Family = r.hints.Family
		}
	}
	return h, true
}

// NoReasoning reports that every matching catalog source publishes the model as
// non-reasoning. Discovery uses it so a new model such as gpt-4.1-mini is not
// saved with reasoning on (Pi would then send an unsupported reasoning field).
// Unknown or disputed models keep the generic default; saved choices win.
func (v View) NoReasoning(providerID, baseURL, modelID string) bool {
	candidates := v.candidates(providerID, baseURL, modelID)
	for _, r := range candidates {
		if r.hints.Reasoning {
			return false
		}
	}
	return len(candidates) > 0
}

func bounded(value string, limit int) string {
	if len(value) > limit {
		return ""
	}
	return value
}

func (v View) candidates(providerID, baseURL, modelID string) []record {
	s := v.current
	if s == nil {
		return nil
	}
	preferred, best, tied := "", 0, false
	for id, p := range s.providers {
		api := p.api
		if api == "" {
			api = officialAPIs[id]
		}
		if score := apiMatch(baseURL, api); score > best {
			preferred, best, tied = id, score, false
		} else if score > 0 && score == best && id != preferred {
			tied = true
		}
	}
	if tied {
		return nil
	}
	if preferred == "" {
		if _, ok := s.providers[strings.ToLower(providerID)]; ok {
			preferred = strings.ToLower(providerID)
		}
	}
	candidates := s.models[strings.ToLower(strings.TrimSpace(modelID))]
	if preferred != "" {
		filtered := []record{}
		for _, r := range candidates {
			if r.provider == preferred {
				filtered = append(filtered, r)
			}
		}
		candidates = filtered
	} else {
		owners := []record{}
		for _, r := range candidates {
			if publishers[r.provider] {
				owners = append(owners, r)
			}
		}
		if len(owners) > 0 {
			candidates = owners
		}
	}
	return candidates
}
func (m *Manager) Status() Status { m.mu.RLock(); defer m.mu.RUnlock(); return m.current.status }

// Refresh is explicit and process-local. Invalid/error responses leave the last
// valid snapshot untouched. Requests have a fixed URL and no provider headers.
func (m *Manager) Refresh(ctx context.Context) (Status, error) {
	if !m.refreshMu.TryLock() {
		return m.Status(), errors.New("catalog refresh already in progress")
	}
	defer m.refreshMu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, SourceURL, nil)
	if err != nil {
		return m.Status(), err
	}
	req.Header.Set("Accept", "application/json")
	res, err := m.client.Do(req)
	if err != nil {
		return m.Status(), errors.New("public model catalog request failed; previous snapshot retained")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return m.Status(), errors.New("public model catalog unavailable; previous snapshot retained")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return m.Status(), errors.New("read public model catalog failed")
	}
	s, err := parse(b)
	if err != nil {
		return m.Status(), err
	}
	s.status.Source = "refreshed"
	s.status.RefreshedAt = time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	m.current = s
	m.mu.Unlock()
	return s.status, nil
}
