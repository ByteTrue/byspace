package server

import (
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// recordIsPiBacked reports whether the record's resolved provider speaks Pi's RPC protocol,
// including configured derived providers that extend Pi (directly or through a chain).
func (s *Server) recordIsPiBacked(rec store.AgentRecord) bool {
	if rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.Protocol != "" {
		return rec.CapabilitySnapshot.Protocol == "pi-rpc"
	}
	return s.providerIsPiBacked(rec.Provider)
}

func (s *Server) providerIsPiBacked(provider string) bool {
	if provider == "" {
		return true
	}
	spec, _, err := s.resolveConfiguredProvider(provider)
	return err == nil && spec.Protocol == "pi-rpc"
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

func (s *Server) validateEffectiveProviderConfigs(config map[string]any) error {
	raw, _ := config["providers"].(map[string]any)
	if len(raw) == 0 {
		return nil
	}
	effective := providers.EffectiveProviderConfigs(raw)
	for id, value := range raw {
		entry, _ := value.(map[string]any)
		if entry == nil {
			continue // structural validation reports this with its field path
		}
		if enabled, present := entry["enabled"].(bool); present && !enabled {
			continue
		}
		spec, err := providers.ResolveConfiguredProviderSpec(id, entry, raw)
		if err != nil {
			return fmt.Errorf("providers.%s: %w", id, err)
		}
		if spec.Protocol != "acp" {
			continue
		}
		launchConfig, _ := effective[id].(map[string]any)
		_, argv, err := providers.ProviderSpecForLaunch(id, launchConfig)
		if err != nil {
			return fmt.Errorf("providers.%s: %w", id, err)
		}
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			return fmt.Errorf("providers.%s: ACP providers need a configured command", id)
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
		return "", fmt.Errorf("Chief provider %q is unavailable: %w", provider, err)
	}
	if !spec.SupportsChief() {
		return "", fmt.Errorf("Chief provider %q is not supported: it must resolve to pi-rpc or opencode-http", provider)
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
