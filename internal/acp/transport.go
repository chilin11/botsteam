package acp

import (
	"context"
	"errors"
	"io"

	"botsteam/internal/piruntime"
)

// Factory returns a piruntime.TransportFactory that executes a Run with the
// official Antigravity ACP agent. The Pi client above it is unchanged: the
// bridge answers the Pi RPC subset BotsTeam uses and emits Pi-shaped events.
func (m *Manager) Factory(rewrite func(string) string) piruntime.TransportFactory {
	return func(ctx context.Context, cfg piruntime.Config, _ io.Writer) (piruntime.ProcessTransport, error) {
		return m.open(ctx, cfg, rewrite)
	}
}

// Local agy native tools are outside the private MCP allowlist. Reject before
// leasing an account or starting a process; a prompt is not an enforcement layer.
func validateTransportMode(cfg piruntime.Config) error {
	if cfg.ProviderID != ProviderID {
		return errors.New("Antigravity transport requires an Antigravity ACP model")
	}
	if cfg.Env["BOTSTEAM_REVIEW_ONLY"] == "1" {
		if cfg.ACPRemoteSocket == "" {
			return errors.New("local ACP automatic review unsupported: native tool read-only enforcement unavailable")
		}
		if cfg.Env["BOTSTEAM_READ_ONLY"] != "1" || cfg.ACPCoordinatorSocket != "" || cfg.ACPBrowserSocket != "" || len(cfg.MCPSnapshot) != 0 {
			return errors.New("invalid read-only SSH review binding")
		}
	}
	return nil
}

func (b *bridge) reportStartupPhase(phase string) {
	if b.cfg.OnStartupPhase != nil && phase != "" {
		b.cfg.OnStartupPhase(phase)
	}
}
