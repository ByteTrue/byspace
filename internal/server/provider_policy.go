package server

import (
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// recordIsPiBacked reports whether the record's resolved provider speaks Pi's RPC protocol,
// including configured derived providers that extend Pi (directly or through a chain).
func (s *Server) recordIsPiBacked(rec store.AgentRecord) bool {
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
	rawProviders, _ := s.store.LoadDaemonConfig()["providers"].(map[string]any)
	effective := providers.EffectiveProviderConfigs(rawProviders)
	cfg, _ := effective[provider].(map[string]any)
	entry, _ := rawProviders[provider].(map[string]any)
	spec, err := providers.ResolveConfiguredProviderSpec(provider, entry, rawProviders)
	return spec, cfg, err
}
