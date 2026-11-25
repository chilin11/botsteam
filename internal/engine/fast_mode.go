package engine

import (
	"botsteam/internal/core"
	"botsteam/internal/piruntime"
)

// applyFastModeEnv freezes per-Bot OpenAI Fast mode for this Run only when the
// Bot has Fast mode enabled AND its effective (provider, model) is an eligible
// GPT model on an OpenAI Responses / Codex Responses wire. A stale switch or a
// conversation model override to a non-GPT/non-Responses model stays inert.
func applyFastModeEnv(env map[string]string, agentDir string, emp *core.Employee) {
	if emp == nil || !emp.FastMode {
		return
	}
	snap := piruntime.ResolveFastMode(agentDir, emp.ProviderID, emp.ModelID, true)
	if !snap.Active || snap.Wire == "" {
		return
	}
	env["BOTSTEAM_FAST_MODE"] = snap.Wire
	env["BOTSTEAM_FAST_MODE_PROVIDER"] = emp.ProviderID
	env["BOTSTEAM_FAST_MODE_MODEL"] = emp.ModelID
}
