package sdk

// Protocol identifies the adapter's wire contract, not its configured provider ID.
type Protocol string

const (
	ProtocolPiRPC        Protocol = "pi-rpc"
	ProtocolClaudeStream Protocol = "claude-stream"
	ProtocolCodexRPC     Protocol = "codex-rpc"
	ProtocolACP          Protocol = "acp"
	ProtocolOpenCodeHTTP Protocol = "opencode-http"
	ProtocolOMPRPC       Protocol = "omp-rpc"
	ProtocolMSP          Protocol = "msp"
	ProtocolMockNative   Protocol = "mock-native"
)

// IsPiRPCProtocol reports whether a provider protocol is Pi's native RPC wire contract.
func IsPiRPCProtocol(protocol Protocol) bool {
	return protocol == ProtocolPiRPC
}

// IsACPProtocol reports whether a provider protocol is the Agent Client Protocol.
func IsACPProtocol(protocol Protocol) bool {
	return protocol == ProtocolACP
}

// AgentCapabilities describes what the selected adapter can actually do. Runtime reporters may
// replace the provider defaults after protocol negotiation.
func DefaultAgentCapabilities() AgentCapabilities {
	return AgentCapabilities{
		SupportsStreaming: true, SupportsSessionPersistence: true, SupportsMcpServers: true,
		SupportsReasoningStream: true, SupportsToolInvocations: true, CanCancel: true,
		CanSelectModel: true, CanSelectThinking: true, SupportsImages: true, SupportsAttachments: true,
	}
}

type ModeDefinition struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Description    string `json:"description,omitempty"`
	Icon           string `json:"icon,omitempty"`
	ColorTier      string `json:"colorTier,omitempty"`
	PermissionTier string `json:"permissionTier,omitempty"`
	IsUnattended   bool   `json:"isUnattended,omitempty"`
	// UnattendedExplicit prevents inherited metadata from overriding an observed false value.
	UnattendedExplicit bool `json:"-"`
}

// CapabilitySnapshot is a last observed session contract, scoped to its configured adapter.
// A nil snapshot means unobserved; false fields in a present snapshot mean unsupported.
type CapabilitySnapshot struct {
	AdapterKey string `json:"adapterKey"`
	// Older persisted snapshots predate protocol identity; new observations populate this field.
	Protocol           Protocol          `json:"protocol,omitempty"`
	Capabilities       AgentCapabilities `json:"capabilities"`
	RewindConversation bool              `json:"rewindConversation"`
	RewindFiles        bool              `json:"rewindFiles"`
	RewindBoth         bool              `json:"rewindBoth"`
	Modes              []ModeDefinition  `json:"modes"`
}

type AgentCapabilities struct {
	SupportsStreaming          bool `json:"supportsStreaming"`
	SupportsSessionPersistence bool `json:"supportsSessionPersistence"`
	SupportsSessionListing     bool `json:"supportsSessionListing"`
	SupportsDynamicModes       bool `json:"supportsDynamicModes"`
	SupportsMcpServers         bool `json:"supportsMcpServers"`
	SupportsReasoningStream    bool `json:"supportsReasoningStream"`
	SupportsToolInvocations    bool `json:"supportsToolInvocations"`
	CanCancel                  bool `json:"canCancel"`
	CanSelectModel             bool `json:"canSelectModel"`
	CanSelectThinking          bool `json:"canSelectThinking"`
	SupportsImages             bool `json:"supportsImages"`
	SupportsAttachments        bool `json:"supportsAttachments"`
	SupportsNativeArchive      bool `json:"supportsNativeArchive"`
	SupportsHistoryImport      bool `json:"supportsHistoryImport"`
	SupportsNativeSubagents    bool `json:"supportsNativeSubagents"`
}
