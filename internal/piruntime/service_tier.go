package piruntime

import (
	"encoding/json"
	"errors"
	"regexp"
)

// GPT eligibility is intentionally narrower than a substring or protocol match.
// A GPT-looking ID alone NEVER grants Fast capability; an explicit declaration is required.
var gptFamily = regexp.MustCompile(`^(?:openai/)?gpt-[0-9]+(?:\.[0-9]+)?[a-z]?(?:-[a-z0-9]+)*$`)

func IsGPTFamily(id string) bool { return gptFamily.MatchString(id) }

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
	State     string `json:"state"` // unsupported, unverified, standard-only, user-tested
}

// ServiceTierCapability never promotes OpenAI-compatible transport, a catalog name,
// or an HTTP success into verified support. This version has no official model allowlist.
// Gateway declarations are user-owned and explicitly labelled as such.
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
	c.Eligible, c.State = true, "unverified"
	var app struct {
		ServiceTier struct {
			Mode         string `json:"mode"`
			Verification string `json:"verification"`
		} `json:"serviceTier"`
	}
	if json.Unmarshal(m.raw["botsteam"], &app) != nil {
		return c
	}
	d := app.ServiceTier
	if d.Mode == "standard" {
		c.State = "standard-only"
		return c
	}
	if (d.Mode == "fast" || d.Mode == "priority") && d.Verification == "user-tested" {
		c.Supported, c.Wire, c.State = true, d.Mode, "user-tested"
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
	mf, err := ReadModelsFile(agentDir)
	if err == nil {
		if provider, ok := mf.Providers[providerID]; ok {
			for _, model := range provider.Models {
				if model.ID == modelID {
					s.Capability = model.ServiceTierCapability(provider.API)
					break
				}
			}
		}
	}
	// Legacy auto is deliberately a no-op, including existing Provider inheritance.
	if pref == "auto" {
		return s, nil
	}
	if pref == "default" {
		if s.Capability.Eligible {
			s.Wire = "default"
		} else if IsGPTFamily(modelID) {
			return s, errors.New("cannot enforce explicit standard tier: GPT service-tier transport is unsupported or unverified")
		}
		return s, nil
	}
	if !s.Capability.Supported {
		return s, errors.New("GPT Fast is unsupported or unverified for this provider/model; declare tested service-tier capability in the model editor first")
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
