package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Reading an Agent must never discover or launch a provider. Persist only observations made by
// its own session, and do not apply them to a different configured adapter after a switch.
func capabilityAdapterKey(provider string, config map[string]any) string {
	spec := providers.ResolveProviderSpecWithConfig(provider, config)
	encoded, _ := json.Marshal([]any{provider, spec.Protocol, config})
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}

func (s *Server) agentCapabilities(rec store.AgentRecord, session providers.ManagedSession) sdk.CapabilitySnapshot {
	config := s.providerConfigFor(rec.Provider)
	key := capabilityAdapterKey(rec.Provider, config)
	if session != nil && rec.CapabilitySnapshot != nil {
		key = rec.CapabilitySnapshot.AdapterKey
	}
	if session == nil && rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.AdapterKey == key {
		return *rec.CapabilitySnapshot
	}
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, config)
	caps := providers.CapabilitiesForConfig(rec.Provider, config, session)
	rewind := rewindCapabilitiesForSession(rec.Provider, session)
	modes := spec.Modes
	if spec.Protocol == "acp" {
		modes = nil
	}
	if session != nil && rec.CapabilitySnapshot != nil {
		modes = rec.CapabilitySnapshot.Modes
	}
	if session == nil {
		rewind = providers.RewindCapabilities{}
		switch spec.Protocol {
		case "pi-rpc":
			rewind = providers.RewindCapabilitiesFor("pi")
		case "claude-stream":
			rewind = providers.RewindCapabilitiesFor("claude")
		case "codex-rpc":
			rewind = providers.RewindCapabilitiesFor("codex")
		case "omp-rpc":
			rewind = providers.RewindCapabilitiesFor("omp")
		case "mock":
			rewind = providers.RewindCapabilitiesFor("mock")
			// OpenCode's version is unknown before negotiation. No rewind mode is promised.
		}
	}
	if reporter, ok := session.(interface {
		AvailableModes() []providers.ModeDefinition
	}); ok {
		modes = reporter.AvailableModes()
	}
	if modes == nil {
		modes = []providers.ModeDefinition{}
	}
	return sdk.CapabilitySnapshot{AdapterKey: key, Capabilities: caps, Modes: modes,
		RewindConversation: rewind.Conversation, RewindFiles: rewind.Files, RewindBoth: rewind.SupportsRewindBoth()}
}
