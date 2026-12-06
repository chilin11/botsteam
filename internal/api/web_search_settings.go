package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	searchDuck  = "duckduckgo"
	searchBrave = "brave"
)

type webSearchConfig struct {
	Provider string `json:"provider"`
	Revision int    `json:"revision"`
	APIKey   string `json:"api_key,omitempty"`
}

func (c webSearchConfig) validate() error {
	switch c.Provider {
	case searchDuck:
		if c.APIKey != "" {
			return errors.New("DuckDuckGo does not use an API key")
		}
	case searchBrave:
		if c.APIKey == "" || len(c.APIKey) > 512 || strings.IndexFunc(c.APIKey, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
			return errors.New("a valid Brave Search API key is required")
		}
	default:
		return errors.New("unknown web search provider")
	}
	return nil
}

func (s *Server) webSearchConfigPath() string {
	return filepath.Join(s.agentDir(), "web-search.json")
}

func loadWebSearchConfig(path string) (webSearchConfig, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return webSearchConfig{Provider: searchDuck}, nil
	}
	if err != nil {
		return webSearchConfig{}, err
	}
	defer f.Close()
	var cfg webSearchConfig
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return cfg, errors.New("invalid web search settings file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &cfg) != nil || cfg.Revision < 0 {
		return cfg, errors.New("invalid web search settings file")
	}
	return cfg, cfg.validate()
}

func saveWebSearchConfig(path string, cfg webSearchConfig) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".web-search-*") // mode 0600; never write credentials into the project
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(cfg); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s *Server) webSearchRoutes() {
	s.mux.HandleFunc("GET /api/web-search/settings", s.handleWebSearchSettings)
	s.mux.HandleFunc("POST /api/web-search/settings", s.handleWebSearchSettings)
}

func (s *Server) handleWebSearchSettings(w http.ResponseWriter, r *http.Request) {
	s.webSearchMu.Lock()
	defer s.webSearchMu.Unlock()
	path := s.webSearchConfigPath()
	cfg, err := loadWebSearchConfig(path)
	if err != nil {
		writeError(w, 500, "could not read web search settings")
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Provider string `json:"provider"`
			Revision *int   `json:"revision"`
			APIKey   string `json:"api_key"`
		}
		if decode(r, &req) != nil || req.Revision == nil {
			writeError(w, 400, "invalid web search settings")
			return
		}
		if *req.Revision != cfg.Revision {
			writeError(w, 409, "web search settings changed; reload before saving")
			return
		}
		cfg.Provider = req.Provider
		if cfg.Provider == searchDuck {
			cfg.APIKey = ""
		} else if key := strings.TrimSpace(req.APIKey); key != "" {
			cfg.APIKey = key
		}
		if err := cfg.validate(); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		cfg.Revision++
		if err := saveWebSearchConfig(path, cfg); err != nil {
			writeError(w, 500, "could not save web search settings")
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"provider": cfg.Provider, "revision": cfg.Revision, "has_api_key": cfg.APIKey != ""})
}
