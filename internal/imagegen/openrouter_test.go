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
	"reflect"
	"testing"
)

func TestOpenRouterImageRoutes(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pngData.Bytes())
	dataURL := "data:image/png;base64," + encoded
	for protocol, suffix := range map[string]string{OpenRouterChatImages: "/chat/completions", OpenRouterImages: "/images"} {
		t.Run(protocol, func(t *testing.T) {
			calls := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls <- r.URL.Path
				if r.Method != http.MethodPost || r.URL.Path != "/proxy/api/v1"+suffix || r.Header.Get("Authorization") != "Bearer fixture-key" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("wrong route or headers", r.Method, r.URL.Path)
				}
				var request struct {
					Model           string   `json:"model"`
					Prompt          string   `json:"prompt"`
					ResponseFormat  string   `json:"response_format"`
					Modalities      []string `json:"modalities"`
					Stream          *bool    `json:"stream"`
					InputReferences []struct {
						Type     string               `json:"type"`
						ImageURL struct{ URL string } `json:"image_url"`
					} `json:"input_references"`
					Messages []struct {
						Role    string `json:"role"`
						Content []struct {
							Type     string               `json:"type"`
							Text     string               `json:"text"`
							ImageURL struct{ URL string } `json:"image_url"`
						} `json:"content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "fixture/image" {
					t.Error("bad request model or JSON", request.Model, err)
				}
				if protocol == OpenRouterChatImages {
					if !reflect.DeepEqual(request.Modalities, []string{"image", "text"}) || request.Stream == nil || *request.Stream || request.Prompt != "" || len(request.InputReferences) != 0 || len(request.Messages) != 1 {
						t.Error("expected only chat request fields")
					} else if message := request.Messages[0]; message.Role != "user" || len(message.Content) != 2 || message.Content[0].Text != "make it blue" || message.Content[1].Type != "image_url" || message.Content[1].ImageURL.URL != dataURL {
						t.Error("missing chat prompt or image reference")
					}
					_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"images":[{"image_url":{"url":"` + dataURL + `"}}]}}]}`))
				} else {
					if request.Prompt != "make it blue" || request.ResponseFormat != "b64_json" || len(request.Messages) != 0 || len(request.InputReferences) != 1 || request.InputReferences[0].Type != "image_url" || request.InputReferences[0].ImageURL.URL != dataURL {
						t.Error("wrong dedicated images request fields")
					}
					_, _ = w.Write([]byte(`{"data":[{"b64_json":"` + encoded + `"}]}`))
				}
			}))
			defer server.Close()
			config := Config{ProviderID: "fixture", ModelID: "fixture/image", Protocol: protocol}
			provider := Provider{BaseURL: server.URL + "/proxy/api/v1/chat/completions/", Key: "fixture-key"}
			result, err := Generate(context.Background(), provider, config, "make it blue", []Image{{Data: pngData.Bytes(), MIME: "image/png"}})
			if err != nil || !bytes.Equal(result.Data, pngData.Bytes()) || len(calls) != 1 {
				t.Fatal("wrong image or number of requests", result.MIME, len(calls), err)
			}
		})
	}
}

func TestOpenRouterChatRejectsNonInlineImages(t *testing.T) {
	body := []byte(`{"choices":[{"message":{"images":[{"image_url":{"url":"https://example.invalid/image.png"}}]}}]}`)
	if got := openRouterChatResponse(body); got != "" {
		t.Fatal("accepted an external image URL")
	}
}
