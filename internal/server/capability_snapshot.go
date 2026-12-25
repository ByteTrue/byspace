package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/store"
)

// Reading an Agent must never discover or launch a provider. Persist only observations made by
// its own session, and do not apply them to a different configured adapter after a switch.
func (s *Server) capabilityAdapterKey(rec store.AgentRecord, config map[string]any, env []string) (string, error) {
	launch := providers.LaunchConfig{Provider: rec.Provider, ProviderConfig: config, Env: env}
	if (rec.Provider == "pi" || rec.Provider == "") && providers.ResolveProviderSpecWithConfig(rec.Provider, config).Protocol == sdk.ProtocolPiRPC {
		launch.CommandOverride = s.piCommand
	}
	spec, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return "", err
	}
	if spec.Protocol == sdk.ProtocolOpenCodeHTTP {
		command = strings.TrimSuffix(command, " acp")
	}
	env = execres.AppendStandardDirs(env)
	environment := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || strings.EqualFold(key, agentCredentialEnv) {
			continue
		}
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		environment[key] = value
	}
	resolved := execres.LookupEnv(command, env)
	identities := []string{}
	if strings.ContainsAny(command, `/\`) {
		identities = append(identities, providerBinaryFileIdentity(resolved))
	} else {
		for _, candidate := range execres.EnumerateEnv(command, env) {
			identities = append(identities, providerBinaryFileIdentity(candidate))
		}
	}
	// Only inspect metadata for explicit absolute launcher arguments, never file contents.
	for _, path := range argv {
		if !filepath.IsAbs(path) || path == resolved {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			identities = append(identities, providerBinaryFileIdentity(path))
		}
	}
	encoded, _ := json.Marshal([]any{rec.Provider, spec.Protocol, rec.Cwd, s.version, config, command, resolved, argv, environment, identities})
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func (s *Server) agentCapabilities(rec store.AgentRecord, session providers.ManagedSession) sdk.CapabilitySnapshot {
	config := s.providerConfigFor(rec.Provider)
	key := ""
	if session != nil && rec.CapabilitySnapshot != nil {
		key = rec.CapabilitySnapshot.AdapterKey
	} else {
		var err error
		key, err = s.capabilityAdapterKey(rec, config, s.agentEnvWithCredential(rec, ""))
		if err != nil {
			protocol := providers.ResolveProviderSpecWithConfig(rec.Provider, config).Protocol
			return sdk.CapabilitySnapshot{Protocol: protocol, Modes: []providers.ModeDefinition{}}
		}
	}
	if session == nil && rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.AdapterKey == key {
		observed := *rec.CapabilitySnapshot
		observed.Modes = slices.Clone(rec.CapabilitySnapshot.Modes)
		if observed.Modes == nil {
			observed.Modes, _ = s.providerModesForConfig(rec.Provider, rec.Cwd, nil, config)
		}
		return observed
	}
	return s.capabilitySnapshot(rec, config, session, key)
}

func (s *Server) capabilitySnapshot(rec store.AgentRecord, config map[string]any, session providers.ManagedSession, key string) sdk.CapabilitySnapshot {
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, config)
	caps := providers.CapabilitiesForConfig(rec.Provider, config, session)
	if _, reports := session.(providers.CapabilityReporter); !reports && session != nil &&
		rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.AdapterKey == key {
		// A wrapper session may hide negotiated reporters; keep the contract this runtime already observed.
		caps = rec.CapabilitySnapshot.Capabilities
	}
	rewind := rewindCapabilitiesForSession(rec.Provider, session)
	var modes []providers.ModeDefinition
	if session != nil && rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.Modes != nil {
		modes = slices.Clone(rec.CapabilitySnapshot.Modes)
		if reporter, ok := session.(providers.ModeReporter); ok {
			// Keep the metadata of this running adapter, not a newly edited provider config.
			modes = providers.DecorateModes(reporter.AvailableModes(), modes)
		}
	} else {
		modes, _ = s.providerModesForConfig(rec.Provider, rec.Cwd, session, config)
	}
	if session == nil {
		rewind = providers.RewindCapabilities{}
		switch spec.Protocol {
		case sdk.ProtocolPiRPC:
			rewind = providers.RewindCapabilitiesFor("pi")
		case sdk.ProtocolClaudeStream:
			rewind = providers.RewindCapabilitiesFor("claude")
		case sdk.ProtocolCodexRPC:
			rewind = providers.RewindCapabilitiesFor("codex")
		case sdk.ProtocolOMPRPC:
			rewind = providers.RewindCapabilitiesFor("omp")
		case sdk.ProtocolMockNative:
			rewind = providers.RewindCapabilitiesFor("mock")
			// OpenCode's version is unknown before negotiation. No rewind mode is promised.
		}
	}
	if modes != nil {
		if session != nil {
			caps.SupportsDynamicModes = caps.SupportsDynamicModes && len(modes) > 0
		} else if providers.HasDynamicModes(spec) {
			caps.SupportsDynamicModes = len(modes) > 0
		}
	}
	protocol := spec.Protocol
	if session != nil && rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.Protocol != "" {
		// The running session keeps the adapter it was launched with. A config edit changes the
		// next launch, not the transcript format this runtime already owns.
		protocol = rec.CapabilitySnapshot.Protocol
	}
	return sdk.CapabilitySnapshot{AdapterKey: key, Protocol: protocol, Capabilities: caps, Modes: modes,
		RewindConversation: rewind.Conversation, RewindFiles: rewind.Files, RewindBoth: rewind.SupportsRewindBoth()}
}
