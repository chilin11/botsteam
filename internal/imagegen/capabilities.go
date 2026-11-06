package imagegen

import (
	"regexp"
	"slices"
	"strings"
)

// Image reasoning is independent of Bot chat reasoning. Never derive it from
// ModelSpec.Reasoning/ThinkingLevelMap: those describe the chat API, not images.
// Sources: https://developers.openai.com/api/docs/guides/image-generation
// and https://ai.google.dev/gemini-api/docs/image-generation#thinking-levels
// Unknown models keep provider defaults; aliases are not guessed.
type Capabilities struct {
	ThinkingParameter string   `json:"thinking_parameter,omitempty"`
	ThinkingLevels    []string `json:"thinking_levels"`
	ThinkingDefault   string   `json:"thinking_default,omitempty"`
}

var imageComplexityModel = regexp.MustCompile(`^gpt-image-2\.(5|6)-(sunburst|flare)(-\d{4}-\d{2}-\d{2})?$`)

func ModelCapabilities(protocol, model string) Capabilities {
	model = strings.ToLower(model)
	if index := strings.LastIndex(model, "/"); index >= 0 {
		model = model[index+1:]
	}
	caps := Capabilities{ThinkingLevels: []string{}}
	if protocol == OpenAI && imageComplexityModel.MatchString(model) {
		return Capabilities{"complexity", []string{"low", "medium", "high"}, "high"}
	}
	if protocol == Gemini {
		model = strings.TrimSuffix(model, "-preview")
		switch model {
		case "gemini-nano-banana-2.1":
			return Capabilities{"thinkingLevel", []string{"minimal", "medium", "high"}, "medium"}
		case "gemini-3.1-flash-image", "gemini-3.1-flash-lite-image":
			return Capabilities{"thinkingLevel", []string{"minimal", "high"}, "minimal"}
		}
	}
	return caps
}

func (c Capabilities) Allows(level string) bool {
	return level == "" || slices.Contains(c.ThinkingLevels, level)
}

// Only a display/ranking hint, never proof that a gateway can generate images.
func ImageCandidate(model string) bool {
	model = strings.ToLower(model)
	for _, token := range []string{"image", "imagen", "banana", "dall-e", "flux", "stable-diffusion"} {
		if strings.Contains(model, token) {
			return true
		}
	}
	return false
}
