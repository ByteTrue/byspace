package server

import (
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// recordIsPiBacked reports whether the record's resolved provider speaks Pi's RPC protocol,
// including configured derived providers that extend Pi (directly or through a chain).
func (s *Server) recordIsPiBacked(rec store.AgentRecord) bool {
	if rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.Protocol != "" {
		return sdk.IsPiRPCProtocol(rec.CapabilitySnapshot.Protocol)
	}
	// Persisted snapshots written before Protocol was recorded use the provider config as their only source.
	return s.providerIsPiBacked(rec.Provider)
}

func (s *Server) providerIsPiBacked(provider string) bool {
	if provider == "" {
		return true
	}
	spec, _, err := s.resolveConfiguredProvider(provider)
	return err == nil && sdk.IsPiRPCProtocol(spec.Protocol)
}

type providerConfigValidationError struct {
	Provider string
	Reason   string
}

func (e *providerConfigValidationError) Error() string {
	return fmt.Sprintf("providers.%s: %s", e.Provider, e.Reason)
}

type chiefProviderValidationError struct {
	Provider string
	Reason   string
}

func (e *chiefProviderValidationError) Error() string {
	return fmt.Sprintf("Chief provider %q %s", e.Provider, e.Reason)
}

type providerConfigReloadFailure struct {
	Provider string `json:"provider"`
	Reason   string `json:"reason"`
}

type chiefProviderReloadFailure struct {
	Provider          string `json:"provider"`
	Reason            string `json:"reason"`
	MainAgentRetained bool   `json:"mainAgentRetained"`
}

// resolveConfiguredProvider resolves one provider against the raw configured provider map.
// It never launches or probes a provider.
func (s *Server) resolveConfiguredProvider(provider string) (providers.ProviderSpec, map[string]any, error) {
	return s.resolveConfiguredProviderIn(provider, s.store.LoadDaemonConfig())
}

func (s *Server) resolveConfiguredProviderIn(provider string, daemonConfig map[string]any) (providers.ProviderSpec, map[string]any, error) {
	rawProviders, _ := daemonConfig["providers"].(map[string]any)
	effective := providers.EffectiveProviderConfigs(rawProviders)
	cfg, _ := effective[provider].(map[string]any)
	entry, _ := rawProviders[provider].(map[string]any)
	spec, err := providers.ResolveConfiguredProviderSpec(provider, entry, rawProviders)
	return spec, cfg, err
}

func (s *Server) validateEffectiveProviderConfigs(config map[string]any) *providerConfigValidationError {
	raw, _ := config["providers"].(map[string]any)
	if len(raw) == 0 {
		return nil
	}
	effective := providers.EffectiveProviderConfigs(raw)
	for id, value := range raw {
		entry, ok := value.(map[string]any)
		if !ok {
			return &providerConfigValidationError{Provider: id, Reason: "provider config must be an object"}
		}
		if enabled, present := entry["enabled"].(bool); present && !enabled {
			continue
		}
		spec, err := providers.ResolveConfiguredProviderSpec(id, entry, raw)
		if err != nil {
			return &providerConfigValidationError{Provider: id, Reason: err.Error()}
		}
		if !sdk.IsACPProtocol(spec.Protocol) {
			continue
		}
		launchConfig, _ := effective[id].(map[string]any)
		_, argv, err := providers.ProviderSpecForLaunch(id, launchConfig)
		if err != nil {
			return &providerConfigValidationError{Provider: id, Reason: err.Error()}
		}
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			return &providerConfigValidationError{Provider: id, Reason: "ACP providers need a configured command"}
		}
	}
	return nil
}

func (s *Server) validateChiefProvider(provider string) (string, error) {
	return s.validateChiefProviderIn(provider, s.store.LoadDaemonConfig())
}

func (s *Server) validateChiefProviderIn(provider string, daemonConfig map[string]any) (string, error) {
	provider = chief.NormalizeProvider(provider)
	spec, _, err := s.resolveConfiguredProviderIn(provider, daemonConfig)
	if err != nil {
		return "", &chiefProviderValidationError{Provider: provider, Reason: fmt.Sprintf("is unavailable: %v", err)}
	}
	if !spec.SupportsChief() {
		return "", &chiefProviderValidationError{Provider: provider, Reason: "is not supported: it must resolve to pi-rpc or opencode-http"}
	}
	return provider, nil
}

func (s *Server) validateEffectiveChiefConfig(existing, patch map[string]any) error {
	effective := store.EffectiveDaemonConfig(existing, patch)
	chiefConfig, _ := effective["chief"].(map[string]any)
	provider, _ := chiefConfig["provider"].(string)
	if _, err := s.validateChiefProviderIn(provider, effective); err != nil {
		return fmt.Errorf("chief.provider: %w", err)
	}
	return nil
}
