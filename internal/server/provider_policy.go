package server

import (
	"errors"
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
	// Only an observed protocol overrides the configured provider. A snapshot of
	// capabilities alone says nothing about the on-disk transcript format.
	if rec.CapabilitySnapshot != nil && rec.CapabilitySnapshot.Protocol != "" {
		return sdk.IsPiRPCProtocol(rec.CapabilitySnapshot.Protocol)
	}
	return s.providerIsPiBacked(rec.Provider)
}

func (s *Server) providerIsPiBacked(provider string) bool {
	if provider == "" {
		return true
	}
	spec, _, err := s.resolveConfiguredProvider(provider)
	return err == nil && sdk.IsPiRPCProtocol(spec.Protocol)
}

type providerValidationFailure struct {
	Provider          string `json:"provider"`
	Code              string `json:"code"`
	Reason            string `json:"reason"`
	MainAgentRetained *bool  `json:"mainAgentRetained,omitempty"`
}

func (e *providerValidationFailure) Error() string {
	if e.Provider == "" {
		return e.Reason
	}
	switch e.Code {
	case "invalid_provider_config":
		return fmt.Sprintf("providers.%s: %s", e.Provider, e.Reason)
	case "chief_provider_unavailable":
		return fmt.Sprintf("Chief provider %q is unavailable: %s", e.Provider, e.Reason)
	case "chief_provider_unsupported":
		return fmt.Sprintf("Chief provider %q is not supported: %s", e.Provider, e.Reason)
	default:
		return e.Reason
	}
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

func providerValidationDetails(err error) *providerValidationFailure {
	var invalid *store.ProviderConfigError
	if errors.As(err, &invalid) {
		return &providerValidationFailure{Code: "invalid_provider_config", Provider: invalid.Provider, Reason: invalid.Reason}
	}
	var failure *providerValidationFailure
	if errors.As(err, &failure) {
		return failure
	}
	return nil
}

// Check the same structural and launch rules on a merged write or a hand-edited
// providers block. Neither path should probe a binary to validate a setting.
func validateDaemonSettings(config map[string]any) error {
	if err := store.ValidateDaemonConfigForProviders(config, providers.ServedProviderIDs()); err != nil {
		return err
	}
	raw, _ := config["providers"].(map[string]any)
	effective := providers.EffectiveProviderConfigs(raw)
	for id, value := range raw {
		entry, _ := value.(map[string]any)
		if entry["enabled"] == false {
			continue
		}
		spec, err := providers.ResolveConfiguredProviderSpec(id, entry, raw)
		if err != nil {
			return &providerValidationFailure{Code: "invalid_provider_config", Provider: id, Reason: err.Error()}
		}
		if !sdk.IsACPProtocol(spec.Protocol) {
			continue
		}
		launchConfig, _ := effective[id].(map[string]any)
		_, argv, err := providers.ProviderSpecForLaunch(id, launchConfig)
		if err != nil {
			return &providerValidationFailure{Code: "invalid_provider_config", Provider: id, Reason: err.Error()}
		}
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			return &providerValidationFailure{Code: "invalid_provider_config", Provider: id, Reason: "ACP providers need a configured command"}
		}
	}
	return nil
}

func (s *Server) validateChiefProvider(provider string) (string, *providerValidationFailure) {
	return s.validateChiefProviderIn(provider, s.store.LoadDaemonConfig())
}

func (s *Server) validateChiefProviderIn(provider string, daemonConfig map[string]any) (string, *providerValidationFailure) {
	provider = chief.NormalizeProvider(provider)
	spec, _, err := s.resolveConfiguredProviderIn(provider, daemonConfig)
	if err != nil {
		return "", &providerValidationFailure{Code: "chief_provider_unavailable", Provider: provider, Reason: err.Error()}
	}
	if !spec.SupportsChief() {
		return "", &providerValidationFailure{Code: "chief_provider_unsupported", Provider: provider, Reason: "it must resolve to pi-rpc or opencode-http"}
	}
	return provider, nil
}

func (s *Server) validateEffectiveChiefConfig(effective map[string]any) *providerValidationFailure {
	provider, err := store.ChiefProviderID(effective["chief"])
	if err != nil {
		return &providerValidationFailure{Code: "chief_provider_unavailable", Reason: err.Error()}
	}
	_, failure := s.validateChiefProviderIn(provider, effective)
	return failure
}
