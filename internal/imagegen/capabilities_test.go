package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestImageThinkingCapabilitiesAndValidation(t *testing.T) {
	for _, tc := range []struct {
		protocol, model, parameter string
		levels                     []string
	}{
		{OpenAI, "gpt-image-2.6-sunburst", "complexity", []string{"low", "medium", "high"}},
		{OpenAI, "openai/gpt-image-2.5-flare-2026-09-08", "complexity", []string{"low", "medium", "high"}},
		{OpenAI, "gpt-image-2", "", []string{}},
		{OpenAI, "custom-image-alias", "", []string{}},
		{Gemini, "models/gemini-3.1-flash-image", "thinkingLevel", []string{"minimal", "high"}},
		{Gemini, "gemini-3.1-flash-lite-image-preview", "thinkingLevel", []string{"minimal", "high"}},
		{Gemini, "gemini-nano-banana-2.1", "thinkingLevel", []string{"minimal", "medium", "high"}},
		{Gemini, "gemini-3-pro-image", "", []string{}},
		{Gemini, "gpt-image-2.6-sunburst", "", []string{}},
		{OpenAI, "gemini-3.1-flash-image", "", []string{}},
	} {
		t.Run(tc.protocol+"/"+tc.model, func(t *testing.T) {
			caps := ModelCapabilities(tc.protocol, tc.model)
			if caps.ThinkingParameter != tc.parameter || !reflect.DeepEqual(caps.ThinkingLevels, tc.levels) {
				t.Fatalf("capabilities=%+v", caps)
			}
			config := Config{ProviderID: "fixture", ModelID: tc.model, Protocol: tc.protocol}
			for _, level := range append([]string{""}, tc.levels...) {
				config.ThinkingLevel = level
				if err := config.Validate(); err != nil {
					t.Fatal(level, err)
				}
			}
			config.ThinkingLevel = "xhigh"
			if err := config.Validate(); err == nil {
				t.Fatal("chat xhigh accepted for image generation")
			}
		})
	}
	config := Config{ProviderID: "fixture", ModelID: "gemini-3.1-flash-image", Protocol: Gemini, ThinkingLevel: "medium"}
	if config.Validate() == nil {
		t.Fatal("unsupported Gemini middle level accepted")
	}
}

func TestImageThinkingLegacyAndPersistence(t *testing.T) {
	dir := t.TempDir()
	legacy := []byte(`{"provider_id":"fixture","model_id":"gpt-image-2.6-sunburst","protocol":"openai-images","revision":3}`)
	if err := os.WriteFile(filepath.Join(dir, "image-generation.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(dir)
	if err != nil || config.ThinkingLevel != "" || config.Revision != 3 {
		t.Fatal("legacy default changed", config, err)
	}
	config.ThinkingLevel = "medium"
	if err := Save(dir, config); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || loaded != config {
		t.Fatal("thinking level not persisted", loaded, err)
	}
}

func TestImageThinkingWireParameters(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(picture.Bytes())
	for _, tc := range []struct {
		name, protocol, model, level string
		edit                         bool
	}{
		{"openai default", OpenAI, "gpt-image-2.6-sunburst", "", false},
		{"openai complexity", OpenAI, "gpt-image-2.6-sunburst", "medium", false},
		{"openai edit default", OpenAI, "gpt-image-2.5-flare", "", true},
		{"openai edit complexity", OpenAI, "gpt-image-2.5-flare", "high", true},
		{"gemini default", Gemini, "gemini-3.1-flash-image", "", false},
		{"gemini thinking", Gemini, "gemini-3.1-flash-image", "high", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if tc.edit {
					if r.URL.Path != "/v1/images/edits" || r.ParseMultipartForm(1<<20) != nil {
						t.Error("wrong edit request")
						return
					}
					defer r.MultipartForm.RemoveAll()
					if r.FormValue("complexity") != tc.level || (tc.level == "" && len(r.MultipartForm.Value["complexity"]) != 0) {
						t.Error("edit complexity not independent", r.MultipartForm.Value)
					}
				} else {
					var body map[string]json.RawMessage
					if json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Fatal("invalid JSON")
					}
					for _, key := range []string{"reasoning", "reasoning_effort", "thinking_level"} {
						if _, exists := body[key]; exists {
							t.Errorf("chat parameter %s leaked", key)
						}
					}
					if tc.protocol == Gemini {
						var generation struct {
							Thinking map[string]string `json:"thinkingConfig"`
						}
						_ = json.Unmarshal(body["generationConfig"], &generation)
						if generation.Thinking["thinkingLevel"] != strings.ToUpper(tc.level) || tc.level == "" && generation.Thinking != nil {
							t.Error("Gemini thinking not independent", generation)
						}
						if !strings.HasSuffix(r.URL.Path, "/models/"+tc.model+":generateContent") {
							t.Error("wrong Gemini endpoint")
						}
					} else {
						var level string
						_ = json.Unmarshal(body["complexity"], &level)
						if level != tc.level || tc.level == "" && body["complexity"] != nil {
							t.Error("unexpected image complexity", string(body["complexity"]))
						}
					}
				}
				if tc.protocol == Gemini {
					_ = json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{
						map[string]any{"thought": true, "inlineData": map[string]string{"data": "private-thought-not-an-output-image"}},
						map[string]any{"inlineData": map[string]string{"data": encoded}},
					}}}}})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]string{"b64_json": encoded}}})
				}
			}))
			defer server.Close()
			config := Config{ProviderID: "fixture", ModelID: tc.model, Protocol: tc.protocol, ThinkingLevel: tc.level}
			var references []Image
			if tc.edit {
				references = []Image{{Data: picture.Bytes(), MIME: "image/png"}}
			}
			result, err := Generate(context.Background(), Provider{BaseURL: server.URL + "/v1"}, config, "UI mockup", references)
			if err != nil || result.Width != 3 || calls != 1 {
				t.Fatal("wrong image/request count", result.Width, calls, err)
			}
			config.ThinkingLevel = "xhigh"
			if _, err := Generate(context.Background(), Provider{BaseURL: server.URL}, config, "invalid", nil); err == nil || calls != 1 {
				t.Fatal("invalid level reached image provider")
			}
		})
	}
}
