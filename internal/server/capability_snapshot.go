package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Reading an Agent must never discover or launch a provider. Persist only observations made by
// its own session, and do not apply them to a different configured adapter after a switch.
func (s *Server) capabilityAdapterKey(rec store.AgentRecord, config map[string]any) (string, error) {
	launch := providers.LaunchConfig{Provider: rec.Provider, ProviderConfig: config}
	if rec.Provider == "pi" || rec.Provider == "" {
		launch.CommandOverride = s.piCommand
	}
	spec, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return "", err
	}
	identities := []string{providerBinaryIdentity(command)}
	// Interpreted launchers can change while the interpreter and argv stay the same.
	for _, arg := range argv {
		path := arg
		if !filepath.IsAbs(path) {
			path = filepath.Join(rec.Cwd, path)
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			identities = append(identities, providerBinaryFileIdentity(path))
		}
	}
	encoded, _ := json.Marshal([]any{rec.Provider, spec.Protocol, rec.Cwd, s.version, config, identities})
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func (s *Server) agentCapabilities(rec store.AgentRecord, session providers.ManagedSession) sdk.CapabilitySnapshot {
	config := s.providerConfigFor(rec.Provider)
	key := ""
	if session != nil && rec.CapabilitySnapshot != nil {
		key = rec.CapabilitySnapshot.AdapterKey
	} else {
		var err error
		key, err = s.capabilityAdapterKey(rec, config)
		if err != nil {
			return sdk.CapabilitySnapshot{Modes: []providers.ModeDefinition{}}
		}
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
