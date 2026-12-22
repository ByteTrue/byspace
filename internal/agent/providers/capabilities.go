package providers

import "github.com/ByteTrue/byspace/internal/agent/sdk"

// CapabilityReporter is implemented by sessions whose negotiated protocol differs from the
// provider's static defaults (ACP and versioned OpenCode in particular).
type CapabilityReporter interface {
	Capabilities() sdk.AgentCapabilities
}

// ModeReporter exposes the inventory negotiated by an existing session without starting one.
type ModeReporter interface {
	AvailableModes() []ModeDefinition
}

func defaultAgentCapabilities() sdk.AgentCapabilities {
	return sdk.DefaultAgentCapabilities()
}

func CapabilitiesFor(provider string, session ManagedSession) sdk.AgentCapabilities {
	return CapabilitiesForConfig(provider, nil, session)
}

// CapabilitiesForConfig reads support without starting a provider. Unknown negotiated features
// remain false until a session reports them; configured aliases inherit the adapter, not the ID.
func CapabilitiesForConfig(provider string, config map[string]any, session ManagedSession) sdk.AgentCapabilities {
	if reporter, ok := session.(CapabilityReporter); ok {
		return reporter.Capabilities()
	}
	spec, _, err := ProviderSpecForLaunch(provider, config)
	if err != nil {
		return sdk.AgentCapabilities{}
	}
	return capabilitiesForProtocol(spec.Protocol)
}

func capabilitiesForProtocol(protocol string) sdk.AgentCapabilities {
	if protocol == "acp" {
		return sdk.AgentCapabilities{
			SupportsStreaming: true, SupportsMcpServers: true, SupportsReasoningStream: true,
			SupportsToolInvocations: true, CanCancel: true, SupportsAttachments: true,
		}
	}
	caps := defaultAgentCapabilities()
	switch protocol {
	case "claude-stream", "codex-rpc", "opencode-http", "msp":
		caps.SupportsDynamicModes = true
		caps.SupportsHistoryImport = true
		caps.SupportsNativeSubagents = true
	case "pi-rpc", "omp-rpc":
		caps.SupportsHistoryImport = true
		caps.SupportsNativeSubagents = true
	case "mock-native":
	default:
		return sdk.AgentCapabilities{}
	}
	caps.SupportsSessionListing = caps.SupportsHistoryImport
	caps.SupportsNativeArchive = protocol == "codex-rpc" || protocol == "opencode-http"
	return caps
}

func (s *ClaudeSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol("claude-stream")
}

func (s *OMPManagedSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol("omp-rpc")
}

func (s *MuseSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol("msp")
}
