package server

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/mode"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type createAgentConfig struct {
	Provider         string  `json:"provider"`
	Cwd              string  `json:"cwd"`
	Title            *string `json:"title"`
	Model            *string `json:"model"`
	ThinkingOptionID *string `json:"thinkingOptionId"`
	ModeID           *string `json:"modeId"`
	SystemPrompt     *string `json:"systemPrompt"`
	// ProviderOptions carries provider-specific settings the client configured (reasoning
	// effort, a model provider, sandbox flags). It was absent from this struct, so every
	// value the user set in the provider sheet was silently dropped at create time.
	ProviderOptions map[string]any `json:"providerOptions"`
	// FeatureValues are the provider's own toggles and knobs (mock's scripted-failure counters,
	// a forced assistant response). They live beside providerOptions in the protocol, not inside
	// it, and were absent here: every featureValues the specs set at create time was dropped, so
	// mockPromptRejections, mockSteerAmbiguousFailures and the rest silently did nothing.
	FeatureValues map[string]any                 `json:"featureValues"`
	MCPServers    map[string]sdk.MCPServerConfig `json:"mcpServers"`
}

// Resolve a named bundle once, before any workspace or worktree mutation. The agent
// receives ordinary launch settings, with no link back to the editable profile.
func (s *Server) prepareAgentLaunch(ctx context.Context, cfg *createAgentConfig, target, cwd, workspaceID, caller string) error {
	if target != "" {
		if cfg.Provider != "" || cfg.Model != nil || cfg.ModeID != nil || cfg.ThinkingOptionID != nil || cfg.SystemPrompt != nil || cfg.FeatureValues != nil || cfg.ProviderOptions != nil {
			return fmt.Errorf("Agent profile conflicts with explicit launch settings")
		}
		profiles, err := s.agentProfiles(target)
		if err != nil {
			return err
		}
		p := profiles[0]
		cfg.Provider = strings.TrimSpace(p.Provider)
		if cfg.Provider == "" {
			return fmt.Errorf("Agent profile %q has no provider", target)
		}
		cfg.Model = profileValue(p.Model)
		cfg.ModeID = profileValue(p.ModeID)
		cfg.ThinkingOptionID = profileValue(p.ThinkingOptionID)
		cfg.SystemPrompt = profileValue(p.SystemPrompt)
		cfg.FeatureValues = p.FeatureValues
	}
	if cfg.Cwd == "" && workspaceID != "" {
		ws := s.findWorkspaceRecord(workspaceID)
		if ws == nil {
			return fmt.Errorf("unknown workspace: %s", workspaceID)
		}
		cwd = ws.Cwd
	}
	provider := firstNonEmptyTrimmed(cfg.Provider, "pi")
	override := s.providerConfigFor(provider)
	if !providers.IsKnownProvider(provider) && override == nil {
		return fmt.Errorf("unknown provider %q", provider)
	}
	if override["enabled"] == false {
		return fmt.Errorf("provider %q is disabled", provider)
	}
	spec := providers.ResolveProviderSpecWithConfig(provider, override)
	if cfg.ModeID != nil && !slices.ContainsFunc(spec.Modes, func(m providers.ModeDefinition) bool { return m.ID == *cfg.ModeID }) {
		return fmt.Errorf("unsupported mode %q for provider %q", *cfg.ModeID, provider)
	}
	if _, err := agentmode.Resolve(s.agentModeInput(provider, cfg.ModeID, profileValue(caller))); err != nil {
		return err
	}
	if cfg.Model == nil && cfg.ThinkingOptionID == nil && len(cfg.FeatureValues) == 0 {
		return nil
	}
	models := s.providerModels(ctx, provider, cwd, override)
	modelID := derefOr(cfg.Model, "")
	var chosen *sdk.CatalogModel
	for i, m := range models {
		if (modelID == "" && m.IsDefault) || (modelID != "" && (m.ID == modelID || slices.Contains(m.Aliases, modelID))) {
			if chosen != nil {
				return fmt.Errorf("ambiguous model %q for provider %q", modelID, provider)
			}
			chosen = &models[i]
		}
	}
	if chosen == nil || !chosen.IsSelectable {
		return fmt.Errorf("unsupported model %q for provider %q", modelID, provider)
	}
	if cfg.Model != nil {
		cfg.Model = &chosen.ID
	}
	if cfg.ThinkingOptionID != nil && !slices.ContainsFunc(chosen.ThinkingOptions, func(o sdk.ThinkingOption) bool { return o.ID == *cfg.ThinkingOptionID }) {
		return fmt.Errorf("unsupported thinking option %q for %s/%s", *cfg.ThinkingOptionID, provider, chosen.ID)
	}
	features := providers.ProviderFeaturesForSpec(spec, provider, chosen.ID)
	for key, value := range cfg.FeatureValues {
		if spec.Protocol == "mock-native" && key == "mockAssistantResponse" {
			if _, ok := value.(string); ok {
				continue
			}
		}
		if !slices.ContainsFunc(features, func(f providers.FeatureDefinition) bool { return f.ID == key }) {
			return fmt.Errorf("unsupported feature %q for %s/%s", key, provider, chosen.ID)
		}
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("feature %q requires a boolean", key)
		}
	}
	return nil
}

// Listing models and validating a launch must agree on project discovery and overrides.
func (s *Server) providerModels(ctx context.Context, prov, cwd string, providerCfg map[string]any) []sdk.CatalogModel {
	spec := providers.ResolveProviderSpecWithConfig(prov, providerCfg)
	models := s.discoveredModels(ctx, prov, cwd)
	if spec.Protocol == "claude-stream" {
		// Only saved provider settings may select a directory on the host.
		models = providers.ClaudeModelsWithSettings(s.providerConfigFor(prov))
	}
	if len(models) == 0 && spec.Protocol == "pi-rpc" {
		// A pi-derived profile inherits pi's RPC transport, so it gets pi's probed catalog
		// rather than the placeholder list in its spec.
		models = s.probePiModelsInCwd(ctx, cwd)
	}
	if len(models) == 0 {
		models = spec.Models
	}
	// `models` in a provider override replaces the catalog; ignoring it listed only the generic
	// "<id> Default" row, so a profile with a fixed model list could not be selected at all.
	return providers.MergeProviderModels(prov, providerCfg, models)
}
