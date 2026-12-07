// Package imagegen calls the explicitly selected image provider, never the chat model.
package imagegen

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	OpenAI               = "openai-images"
	Gemini               = "google-generative-ai"
	OpenRouterChatImages = "openrouter-chat-images"
	OpenRouterImages     = "openrouter-images"
	MaxImageBytes        = 20 << 20
)

// Config contains references only. Provider credentials remain in models.json.
type Config struct {
	ProviderID    string `json:"provider_id"`
	ModelID       string `json:"model_id"`
	Protocol      string `json:"protocol"`
	ThinkingLevel string `json:"thinking_level,omitempty"`
	Revision      int64  `json:"revision"`
}

func (c Config) Enabled() bool { return c.ProviderID != "" && c.ModelID != "" }
func (c Config) Validate() error {
	switch c.Protocol {
	case OpenAI, Gemini, OpenRouterChatImages, OpenRouterImages:
	default:
		return errors.New("unsupported image protocol")
	}
	if c.Revision < 0 {
		return errors.New("invalid image settings revision")
	}
	for _, s := range []string{c.ProviderID, c.ModelID} {
		if len(s) > 256 || strings.TrimSpace(s) != s || strings.ContainsAny(s, "\x00\r\n\t") {
			return errors.New("invalid image provider or model ID")
		}
	}
	if (c.ProviderID == "") != (c.ModelID == "") {
		return errors.New("select both an image provider and model, or clear both to disable")
	}
	if !ModelCapabilities(c.Protocol, c.ModelID).Allows(c.ThinkingLevel) || (!c.Enabled() && c.ThinkingLevel != "") {
		return errors.New("image thinking level is not supported by this model and protocol; choose the provider default or a supported image level (never chat xhigh)")
	}

	return nil
}

func Load(dir string) (Config, error) {
	c := Config{Protocol: OpenAI}
	f, err := os.Open(filepath.Join(dir, "image-generation.json"))
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, errors.New("could not read image settings")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &c) != nil {
		return c, errors.New("invalid image settings; existing settings were not replaced")
	}
	return c, c.Validate()
}

func Save(dir string, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WritePrivate(filepath.Join(dir, "image-generation.json"), b)
}

// WritePrivate publishes complete bytes atomically; interrupted writes are never served.
func WritePrivate(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return errors.New("could not create image storage")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".image-*")
	if err != nil {
		return errors.New("could not create private image file")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return errors.New("could not save image file")
	}
	return nil
}
