package piruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Match the model leaf, allowing provider path prefixes without mistaking a
// substring in another model name for GPT. Availability is not provider proof.
var gptFamily = regexp.MustCompile(`(?i)^(?:[^/\\\s]+/)*gpt-[^/\\\s]+$`)

func IsGPTFamily(id string) bool { return gptFamily.MatchString(id) }

// Keep legacy auto values readable; resolution treats every non-Fast value as off.
func NormalizeServiceTier(value string) (string, error) {
	switch value {
	case "", "auto":
		return "auto", nil
	case "default", "fast":
		return value, nil
	default:
		return "", errors.New("service_tier must be auto, default or fast")
	}
}

type ServiceTierCapability struct {
	Eligible  bool   `json:"eligible"`
	Supported bool   `json:"supported"`
	Wire      string `json:"wire,omitempty"`
	State     string `json:"state"` // unsupported, unverified, standard-only, available, user-tested
}

// Matching GPT models may request Fast on supported transports without a custom
// declaration. This is request availability, not evidence of a gateway's actual
// service tier. Explicit standard-only and legacy priority settings still apply.
func (m ModelSpec) ServiceTierCapability(providerAPI string) ServiceTierCapability {
	c := ServiceTierCapability{State: "unsupported"}
	api := providerAPI
	if raw := m.raw["api"]; raw != nil {
		var override string
		if json.Unmarshal(raw, &override) != nil || override == "" {
			return c
		}
		api = override
	}
	if !IsGPTFamily(m.ID) || (api != "openai-completions" && api != "openai-responses") {
		return c
	}
	c.Eligible = true
	var app struct {
		ServiceTier struct {
			Mode         string `json:"mode"`
			Verification string `json:"verification"`
		} `json:"serviceTier"`
	}
	_ = json.Unmarshal(m.raw["botsteam"], &app)
	d := app.ServiceTier
	if d.Mode == "standard" {
		c.State = "standard-only"
		return c
	}
	c.Supported = true
	c.Wire = "fast"
	if d.Mode == "priority" {
		c.Wire = "priority"
	}
	if d.Verification == "user-tested" {
		c.State = "user-tested"
	} else {
		c.State = "available"
	}
	return c
}

// Snapshot contains no endpoint, credential, prompt, history, tools or provider body.
// It is captured once before the Run starts, independently for each Bot.
type ServiceTierSnapshot struct {
	ProviderID string                `json:"provider_id"`
	ModelID    string                `json:"model_id"`
	Preference string                `json:"preference"`
	Wire       string                `json:"wire,omitempty"`
	Capability ServiceTierCapability `json:"capability"`
}

func ResolveServiceTier(agentDir, providerID, modelID, preference string) (ServiceTierSnapshot, error) {
	pref, err := NormalizeServiceTier(preference)
	s := ServiceTierSnapshot{ProviderID: providerID, ModelID: modelID, Preference: pref, Capability: ServiceTierCapability{State: "unverified"}}
	if err != nil {
		return s, err
	}
	if mf, err := ReadModelsFile(agentDir); err == nil {
		if provider, ok := mf.Providers[providerID]; ok {
			// Manual IDs inherit only the explicit Provider transport, never a
			// guessed protocol from the model name or Provider label.
			s.Capability = (ModelSpec{ID: modelID}).ServiceTierCapability(provider.API)
			for _, model := range provider.Models {
				if model.ID == modelID {
					s.Capability = model.ServiceTierCapability(provider.API)
					break
				}
			}
		}
	}
	// Fast is opt-in per Bot. Legacy auto/empty values must not inherit a
	// provider's paid tier. Only supported GPT transports receive the override;
	// turning Fast off on other models/protocols is a harmless no-op.
	if pref != "fast" {
		if s.Capability.Eligible {
			s.Wire = "default"
		}
		return s, nil
	}
	if !s.Capability.Supported {
		if !s.Capability.Eligible {
			return s, fmt.Errorf("GPT Fast is only available for GPT-family models on OpenAI protocol; model %q is ineligible", modelID)
		}
		return s, fmt.Errorf("GPT Fast is disabled for model %q (marked standard-only in settings)", modelID)
	}
	s.Wire = s.Capability.Wire
	return s, nil
}

const MaxServiceTierCalls = 128

type ServiceTierObservation struct {
	Call      int    `json:"call"`
	Phase     string `json:"phase"` // requested, confirmed, fallback, unknown
	Requested string `json:"requested"`
	Actual    string `json:"actual,omitempty"`
}

func (o ServiceTierObservation) Validate() error {
	if o.Call == MaxServiceTierCalls+1 && o.Phase == "unknown" && o.Actual == "" && (o.Requested == "fast" || o.Requested == "priority" || o.Requested == "default") {
		return nil
	}
	if o.Call < 1 || o.Call > MaxServiceTierCalls {
		return errors.New("service-tier call outside bounded range")
	}
	if o.Requested != "fast" && o.Requested != "priority" && o.Requested != "default" {
		return errors.New("invalid requested tier")
	}
	switch o.Phase {
	case "requested", "unknown":
		if o.Actual == "" {
			return nil
		}
	case "confirmed", "fallback":
		if o.Actual == "fast" || o.Actual == "priority" || o.Actual == "default" || o.Actual == "flex" || o.Actual == "scale" {
			return nil
		}
	}
	return errors.New("invalid service-tier observation")
}

func SameServiceTier(a, b string) bool {
	return a == b || ((a == "fast" || a == "priority") && (b == "fast" || b == "priority"))
}
