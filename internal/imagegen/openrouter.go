package imagegen

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// Match the two independent OpenRouter request shapes in Pi v1.8.0:
// packages/ai/src/api/{openrouter-chat-images,openrouter-images}.ts.
func openRouterRequest(c Config, prompt string, references []Image) map[string]any {
	images := make([]map[string]any, 0, len(references))
	for _, ref := range references {
		images = append(images, map[string]any{
			"type": "image_url", "image_url": map[string]string{
				"url": "data:" + ref.MIME + ";base64," + base64.StdEncoding.EncodeToString(ref.Data),
			},
		})
	}
	if c.Protocol == OpenRouterChatImages {
		content := append([]map[string]any{{"type": "text", "text": prompt}}, images...)
		// All chat-image entries in Pi v1.8.0's OpenRouter catalog output both
		// image and text. The application publishes only an inspected image.
		return map[string]any{
			"model": c.ModelID, "stream": false, "modalities": []string{"image", "text"},
			"messages": []any{map[string]any{"role": "user", "content": content}},
		}
	}
	request := map[string]any{"model": c.ModelID, "prompt": prompt, "response_format": "b64_json"}
	if len(images) > 0 {
		request["input_references"] = images
	}
	return request
}

func openRouterChatResponse(body []byte) string {
	var response struct {
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			Error        json.RawMessage `json:"error"`
			FinishReason string          `json:"finish_reason"`
			Message      struct {
				Images []struct {
					ImageURL json.RawMessage `json:"image_url"`
				} `json:"images"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &response) != nil || hasOpenRouterError(response.Error) || len(response.Choices) == 0 {
		return ""
	}
	choice := response.Choices[0]
	if hasOpenRouterError(choice.Error) || (choice.FinishReason != "" && choice.FinishReason != "stop" && choice.FinishReason != "end") {
		return ""
	}
	for _, image := range choice.Message.Images {
		var address string
		if json.Unmarshal(image.ImageURL, &address) != nil {
			var nested struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(image.ImageURL, &nested) != nil {
				continue
			}
			address = nested.URL
		}
		if data := inlineImageBase64(address); data != "" {
			return data
		}
	}
	return ""
}

func hasOpenRouterError(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func inlineImageBase64(address string) string {
	address, ok := strings.CutPrefix(address, "data:")
	if !ok {
		return ""
	}
	metadata, data, ok := strings.Cut(address, ",")
	mime, encoded := strings.CutSuffix(metadata, ";base64")
	if !ok || !encoded || Extension(mime) == "" {
		return ""
	}
	return data
}
