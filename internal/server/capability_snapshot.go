package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	if (rec.Provider == "pi" || rec.Provider == "") && providers.ResolveProviderSpecWithConfig(rec.Provider, config).Protocol == "pi-rpc" {
		launch.CommandOverride = s.piCommand
	}
	spec, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return "", err
	}
	if spec.Protocol == "opencode-http" {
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
			return sdk.CapabilitySnapshot{Modes: []providers.ModeDefinition{}}
		}
	}
	if session == nil && rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.AdapterKey == key {
		return *rec.CapabilitySnapshot
	}
	return capabilitySnapshot(rec, config, session, key)
}

func capabilitySnapshot(rec store.AgentRecord, config map[string]any, session providers.ManagedSession, key string) sdk.CapabilitySnapshot {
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
