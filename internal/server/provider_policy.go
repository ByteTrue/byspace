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

const (
	invalidProviderConfig    = "invalid_provider_config"
	invalidChiefConfig       = "invalid_chief_config"
	chiefProviderUnavailable = "chief_provider_unavailable"
	chiefProviderUnsupported = "chief_provider_unsupported"
)

// ProviderValidationFailure is the rejection returned by daemon config writes and reloads.
type ProviderValidationFailure struct {
	Provider          string `json:"provider"`
	Code              string `json:"code"`
	Reason            string `json:"reason"`
	MainAgentRetained *bool  `json:"mainAgentRetained,omitempty"`
}

func (e *ProviderValidationFailure) Error() string {
	if e.Code == invalidProviderConfig && e.Provider == "" {
		return "providers: " + e.Reason
	}
	if e.Provider == "" {
		return e.Reason
	}
	switch e.Code {
	case invalidProviderConfig:
		return fmt.Sprintf("providers.%s: %s", e.Provider, e.Reason)
	case chiefProviderUnavailable:
		return fmt.Sprintf("Chief provider %q is unavailable: %s", e.Provider, e.Reason)
	case chiefProviderUnsupported:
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

func providerValidationDetails(err error) *ProviderValidationFailure {
	var invalid *store.ProviderConfigError
	if errors.As(err, &invalid) {
		return &ProviderValidationFailure{Code: invalidProviderConfig, Provider: invalid.Provider, Reason: invalid.Reason}
	}
	var malformed *store.ChiefConfigError
	if errors.As(err, &malformed) {
		return &ProviderValidationFailure{Code: invalidChiefConfig, Reason: malformed.Error()}
	}
	var failure *ProviderValidationFailure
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
			return &ProviderValidationFailure{Code: invalidProviderConfig, Provider: id, Reason: err.Error()}
		}
		if !sdk.IsACPProtocol(spec.Protocol) {
			continue
		}
		launchConfig, _ := effective[id].(map[string]any)
		_, argv, err := providers.ProviderSpecForLaunch(id, launchConfig)
		if err != nil {
			return &ProviderValidationFailure{Code: invalidProviderConfig, Provider: id, Reason: err.Error()}
		}
		if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
			return &ProviderValidationFailure{Code: invalidProviderConfig, Provider: id, Reason: "ACP providers need a configured command"}
		}
	}
	return nil
}

func (s *Server) validateChiefProvider(provider string) (string, *ProviderValidationFailure) {
	return s.validateChiefProviderIn(provider, s.store.LoadDaemonConfig())
}

func (s *Server) validateChiefProviderIn(provider string, daemonConfig map[string]any) (string, *ProviderValidationFailure) {
	provider = chief.NormalizeProvider(provider)
	spec, _, err := s.resolveConfiguredProviderIn(provider, daemonConfig)
	if err != nil {
		return "", &ProviderValidationFailure{Code: chiefProviderUnavailable, Provider: provider, Reason: err.Error()}
	}
	if !spec.SupportsChief() {
		return "", &ProviderValidationFailure{Code: chiefProviderUnsupported, Provider: provider, Reason: "it must resolve to pi-rpc or opencode-http"}
	}
	return provider, nil
}

func (s *Server) validateEffectiveChiefConfig(effective map[string]any) *ProviderValidationFailure {
	if err := store.ValidateDaemonConfig(map[string]any{"chief": effective["chief"]}); err != nil {
		return &ProviderValidationFailure{Code: invalidChiefConfig, Reason: err.Error()}
	}
	return s.validateChiefSelection(effective)
}

func (s *Server) validateChiefSelection(effective map[string]any) *ProviderValidationFailure {
	cfg := chief.ParseConfigAny(effective["chief"])
	_, failure := s.validateChiefProviderIn(cfg.Provider, effective)
	return failure
}
