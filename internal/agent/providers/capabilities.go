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

// ModesFor resolves modes for the base provider definition and live native inventory.
// Configured aliases should use ModesForConfig or the server's scoped catalog resolver.
func ModesFor(provider string, session ManagedSession) []ModeDefinition {
	return ModesForConfig(provider, nil, session)
}

// ModesForConfig resolves the configured adapter first. A dynamic adapter without a
// live reporter has an unknown inventory (nil), distinct from an explicit empty list.
func ModesForConfig(provider string, config map[string]any, session ManagedSession) []ModeDefinition {
	spec, _, err := ProviderSpecForLaunch(provider, config)
	if err != nil {
		return nil
	}
	if reporter, ok := session.(ModeReporter); ok {
		return DecorateModes(reporter.AvailableModes(), spec.Modes)
	}
	if HasDynamicModes(spec) {
		return nil
	}
	if spec.Modes == nil {
		return []ModeDefinition{}
	}
	return append([]ModeDefinition{}, spec.Modes...)
}

// ProtocolCapabilities describes the adapter before a session negotiates its inventory.
// Live reports replace (rather than add to) these defaults, including explicit negatives.
type ProtocolCapabilities struct {
	Agent            sdk.AgentCapabilities
	Rewind           RewindCapabilities
	NegotiatedModes  bool
	GlobalCatalog    bool
	Chief            bool
	ToolPolicy       bool
	RuntimeStopProbe bool
}

func CapabilitiesForProtocol(protocol sdk.Protocol) ProtocolCapabilities {
	c := ProtocolCapabilities{Agent: sdk.DefaultAgentCapabilities()}
	switch protocol {
	case sdk.ProtocolACP:
		c.NegotiatedModes = true
		c.Agent = sdk.AgentCapabilities{SupportsStreaming: true, SupportsMcpServers: true, SupportsReasoningStream: true, SupportsToolInvocations: true, CanCancel: true, SupportsAttachments: true}
		return c
	case sdk.ProtocolClaudeStream:
		c.GlobalCatalog, c.RuntimeStopProbe = true, true
		c.Rewind = RewindCapabilities{Conversation: true, Files: true}
	case sdk.ProtocolCodexRPC:
		c.GlobalCatalog, c.RuntimeStopProbe = true, true
		c.Rewind.Conversation = true
		c.Agent.SupportsNativeArchive = true
	case sdk.ProtocolOpenCodeHTTP:
		// Rewind depends on the negotiated server version.
		c.NegotiatedModes, c.Chief, c.RuntimeStopProbe = true, true, true
		c.Agent.SupportsNativeArchive = true
	case sdk.ProtocolPiRPC:
		c.Chief, c.ToolPolicy, c.RuntimeStopProbe = true, true, true
		c.Rewind.Conversation = true
	case sdk.ProtocolOMPRPC:
		c.Rewind.Conversation = true
	case sdk.ProtocolMSP:
		c.GlobalCatalog = true
	case sdk.ProtocolMockNative:
		c.Rewind.Conversation = true
		return c
	default:
		return ProtocolCapabilities{}
	}
	c.Agent.SupportsDynamicModes = protocol != sdk.ProtocolPiRPC && protocol != sdk.ProtocolOMPRPC
	c.Agent.SupportsHistoryImport, c.Agent.SupportsSessionListing, c.Agent.SupportsNativeSubagents = true, true, true
	return c
}

func HasDynamicModes(spec ProviderSpec) bool {
	return CapabilitiesForProtocol(spec.Protocol).NegotiatedModes
}
func (spec ProviderSpec) SupportsChief() bool { return CapabilitiesForProtocol(spec.Protocol).Chief }
func (spec ProviderSpec) CatalogIsGlobal() bool {
	return CapabilitiesForProtocol(spec.Protocol).GlobalCatalog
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

func capabilitiesForProtocol(protocol sdk.Protocol) sdk.AgentCapabilities {
	return CapabilitiesForProtocol(protocol).Agent
}

func (s *ClaudeSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol(sdk.ProtocolClaudeStream)
}

func (s *OMPManagedSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol(sdk.ProtocolOMPRPC)
}

func (s *MuseSession) Capabilities() sdk.AgentCapabilities {
	return capabilitiesForProtocol(sdk.ProtocolMSP)
}
