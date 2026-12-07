package imagegen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"botsteam/internal/piruntime"
)

// No automatic retries: a lost response can already represent a billed generation.
var client = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

type Image struct {
	Data          []byte
	MIME          string
	Width, Height int
}
type Provider struct {
	BaseURL, Key string
	Bearer       bool
}

func Resolve(p piruntime.ProviderConfig) (Provider, error) {
	raw, _ := json.Marshal(p)
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	for _, k := range []string{"headers", "auth", "oauth", "authorization"} {
		if v := fields[k]; len(v) != 0 && string(v) != "null" && string(v) != "{}" {
			return Provider{}, errors.New("image generation does not support custom provider authentication; configure a standard API key")
		}
	}
	var key string
	if v := fields["apiKey"]; len(v) != 0 && json.Unmarshal(v, &key) != nil {
		return Provider{}, errors.New("image provider requires a string API key")
	}
	if envName.MatchString(key) {
		var ok bool
		key, ok = os.LookupEnv(key)
		if !ok {
			return Provider{}, errors.New("image provider API-key environment variable is not set")
		}
	}
	if strings.HasPrefix(key, "!") || strings.ContainsAny(key, "\r\n\x00") {
		return Provider{}, errors.New("image provider API-key commands are not supported")
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return Provider{}, errors.New("image provider needs an absolute HTTP(S) base URL without credentials or query parameters")
	}
	return Provider{BaseURL: p.BaseURL, Key: key, Bearer: p.AuthHeader != nil && *p.AuthHeader}, nil
}

func endpoint(p Provider, c Config, edit bool) (string, error) {
	u, err := url.Parse(p.BaseURL)
	if err != nil {
		return "", errors.New("invalid image endpoint")
	}
	base := strings.TrimRight(u.Path, "/")
	switch c.Protocol {
	case OpenRouterChatImages, OpenRouterImages:
		// A model's configured protocol selects a single billed route. Never
		// infer it from the model ID or retry a failed request on the other route.
		for _, suffix := range []string{"/chat/completions", "/images", "/responses", "/models"} {
			if strings.HasSuffix(base, suffix) {
				base = strings.TrimSuffix(base, suffix)
				break
			}
		}
		if c.Protocol == OpenRouterChatImages {
			u.Path = base + "/chat/completions"
		} else {
			u.Path = base + "/images"
		}
	case Gemini:
		if i := strings.Index(base, "/models/"); i >= 0 {
			base = base[:i]
		}
		base = strings.TrimSuffix(base, "/models")
		if base == "" {
			base = "/v1beta"
		}
		model := strings.TrimPrefix(c.ModelID, "models/")
		if strings.ContainsAny(model, "/?#\\") || model == "." || model == ".." {
			return "", errors.New("Gemini image model must be a model ID, not a URL or path")
		}
		u.Path = base + "/models/" + model + ":generateContent"
	case OpenAI:
		for _, suffix := range []string{"/images/generations", "/images/edits", "/chat/completions", "/responses", "/models"} {
			base = strings.TrimSuffix(base, suffix)
		}
		if base == "" {
			base = "/v1"
		}
		u.Path = base + "/images/generations"
		if edit {
			u.Path = base + "/images/edits"
		}
	}
	u.RawPath = ""
	return u.String(), nil
}

func Generate(ctx context.Context, p Provider, c Config, prompt string, references []Image) (Image, error) {
	if strings.TrimSpace(prompt) == "" || len(prompt) > 32000 || len(references) > 4 {
		return Image{}, errors.New("prompt required (<=32000 bytes); at most four reference images")
	}
	if err := c.Validate(); err != nil {
		return Image{}, err
	}
	if !c.Enabled() {
		return Image{}, errors.New("set the default image model in Settings > Image generation first")
	}
	address, err := endpoint(p, c, len(references) > 0)
	if err != nil {
		return Image{}, err
	}
	var body bytes.Buffer
	contentType := "application/json"
	if c.Protocol == OpenRouterChatImages || c.Protocol == OpenRouterImages {
		err = json.NewEncoder(&body).Encode(openRouterRequest(c, prompt, references))
	} else if c.Protocol == Gemini {
		parts := []any{map[string]any{"text": prompt}}
		for _, ref := range references {
			parts = append(parts, map[string]any{"inlineData": map[string]string{"mimeType": ref.MIME, "data": base64.StdEncoding.EncodeToString(ref.Data)}})
		}
		generation := map[string]any{"responseModalities": []string{"TEXT", "IMAGE"}}
		if c.ThinkingLevel != "" {
			generation["thinkingConfig"] = map[string]string{"thinkingLevel": strings.ToUpper(c.ThinkingLevel)}
		}
		err = json.NewEncoder(&body).Encode(map[string]any{"contents": []any{map[string]any{"role": "user", "parts": parts}}, "generationConfig": generation})
	} else if len(references) == 0 {
		request := map[string]any{"model": c.ModelID, "prompt": prompt, "n": 1}
		if c.ThinkingLevel != "" {
			request["complexity"] = c.ThinkingLevel
		}
		err = json.NewEncoder(&body).Encode(request)
	} else {
		writer := multipart.NewWriter(&body)
		for _, pair := range [][2]string{{"model", c.ModelID}, {"prompt", prompt}, {"n", "1"}, {"complexity", c.ThinkingLevel}} {
			if pair[1] == "" {
				continue
			}
			if err = writer.WriteField(pair[0], pair[1]); err != nil {
				break
			}
		}
		for i, ref := range references {
			if err != nil {
				break
			}
			field := "image"
			if len(references) > 1 {
				field = "image[]"
			}
			var part io.Writer
			part, err = writer.CreatePart(textproto.MIMEHeader{"Content-Disposition": {fmt.Sprintf(`form-data; name="%s"; filename="reference-%d%s"`, field, i+1, Extension(ref.MIME))}, "Content-Type": {ref.MIME}})
			if err == nil {
				_, err = part.Write(ref.Data)
			}
		}
		if closeErr := writer.Close(); err == nil {
			err = closeErr
		}
		contentType = writer.FormDataContentType()
	}
	if err != nil {
		return Image{}, errors.New("could not encode image request")
	}
	req, err := http.NewRequestWithContext(ctx, "POST", address, &body)
	if err != nil {
		return Image{}, errors.New("could not create image request")
	}
	req.Header.Set("Content-Type", contentType)
	if p.Key != "" {
		if c.Protocol == Gemini && !p.Bearer {
			req.Header.Set("x-goog-api-key", p.Key)
		} else {
			req.Header.Set("Authorization", "Bearer "+p.Key)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Image{}, ctx.Err()
		}
		return Image{}, errors.New("image provider connection failed or timed out; the request was not retried (it may have been charged)")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return Image{}, fmt.Errorf("image provider returned HTTP %d; check image API support, model access and credentials (not retried)", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 32<<20+1))
	if err != nil || len(b) > 32<<20 {
		return Image{}, errors.New("image response is incomplete or exceeds 32 MiB; request not retried")
	}
	var encoded string
	if c.Protocol == OpenRouterChatImages {
		encoded = openRouterChatResponse(b)
	} else if c.Protocol == Gemini {
		var response struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Thought    bool `json:"thought"`
						InlineData struct {
							Data string `json:"data"`
						} `json:"inlineData"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal(b, &response) == nil {
			for _, candidate := range response.Candidates {
				for _, part := range candidate.Content.Parts {
					if !part.Thought && part.InlineData.Data != "" {
						encoded = part.InlineData.Data
						break
					}
				}
				if encoded != "" {
					break
				}
			}
		}
	} else {
		var response struct {
			Error json.RawMessage `json:"error"`
			Data  []struct {
				Base64 string `json:"b64_json"`
				URL    string `json:"url"`
			} `json:"data"`
		}
		if json.Unmarshal(b, &response) == nil && len(response.Data) > 0 && (c.Protocol != OpenRouterImages || !hasOpenRouterError(response.Error)) {
			encoded = response.Data[0].Base64
			if c.Protocol == OpenRouterImages && strings.HasPrefix(encoded, "data:") {
				encoded = inlineImageBase64(encoded)
			}
			if encoded == "" && response.Data[0].URL != "" {
				return Image{}, errors.New("image provider returned a URL only; use an image model/API that returns b64_json (arbitrary URLs are not fetched)")
			}
		}
	}
	if encoded == "" || len(encoded) > base64.StdEncoding.EncodedLen(MaxImageBytes) {
		return Image{}, errors.New("image provider returned no supported image or the image exceeds 20 MiB")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return Image{}, errors.New("image provider returned invalid base64")
	}
	return Inspect(data)
}
