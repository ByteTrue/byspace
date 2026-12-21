package providers

import "github.com/ByteTrue/byspace/internal/agent/sdk"

// CapabilityReporter is implemented by sessions whose negotiated protocol differs from the
// provider's static defaults (ACP and versioned OpenCode in particular).
type CapabilityReporter interface {
	Capabilities() sdk.AgentCapabilities
}

// ModesFor uses the negotiated catalog for providers whose spec leaves mode ownership native.
func ModesFor(provider string, session ManagedSession) []ModeDefinition {
	modes := GetProviderSpec(provider).Modes
	if len(modes) > 0 {
		return modes
	}
	if reporter, ok := session.(interface{ AvailableModes() []ModeDefinition }); ok {
		return reporter.AvailableModes()
	}
	return modes
}

func defaultAgentCapabilities() sdk.AgentCapabilities {
	return sdk.DefaultAgentCapabilities()
}

// CapabilitiesFor uses adapter defaults until a live session can report negotiated support.
func CapabilitiesFor(provider string, session ManagedSession) sdk.AgentCapabilities {
	if reporter, ok := session.(CapabilityReporter); ok {
		return reporter.Capabilities()
	}
	return defaultAgentCapabilities()
}
