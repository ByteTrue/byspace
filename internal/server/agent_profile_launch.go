package server

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type launchSelection struct {
	BadToolPolicy    json.RawMessage `json:"toolPolicy,omitempty"`
	Provider         *string         `json:"provider"`
	Model            *string         `json:"model"`
	ThinkingOptionID *string         `json:"thinkingOptionId"`
	ModeID           *string         `json:"modeId"`
	FeatureValues    map[string]any  `json:"featureValues"`
}

type createAgentConfig struct {
	launchSelection
	ToolPolicy   json.RawMessage `json:"toolPolicy,omitempty"`
	Cwd          string          `json:"cwd"`
	Title        *string         `json:"title"`
	SystemPrompt *string         `json:"systemPrompt"`
	// ProviderOptions carries provider-specific settings the client configured (reasoning
	// effort, a model provider, sandbox flags). It was absent from this struct, so every
	// value the user set in the provider sheet was silently dropped at create time.
	ProviderOptions map[string]any                 `json:"providerOptions"`
	MCPServers      map[string]sdk.MCPServerConfig `json:"mcpServers"`
}

// Resolve and validate catalog selections before any workspace or worktree mutation.
// The composer supplies a complete config that can include provider-native settings.
func (s *Server) prepareAgentLaunch(ctx context.Context, cfg *createAgentConfig, target string, selection *launchSelection, cwd, workspaceID, caller string) error {
	if cfg.Provider != nil && strings.TrimSpace(*cfg.Provider) == "" {
		return fmt.Errorf("provider id is required")
	}
	if cfg.ToolPolicy == nil && target == "" && selection == nil && cfg.Model == nil && cfg.ModeID == nil && cfg.ThinkingOptionID == nil && len(cfg.FeatureValues) == 0 {
		if cfg.Provider != nil {
			_, err := selectProvider(*cfg.Provider, s.store.LoadDaemonConfig())
			return err
		}
		return nil
	}
	explicit := cfg.Provider != nil || cfg.Model != nil || cfg.ModeID != nil || cfg.ThinkingOptionID != nil || cfg.SystemPrompt != nil || cfg.FeatureValues != nil || cfg.ProviderOptions != nil
	if target != "" {
		if selection != nil || explicit {
			return fmt.Errorf("Agent profile conflicts with explicit launch settings")
		}
		profiles, err := s.agentProfiles(target)
		if err != nil {
			return err
		}
		p := profiles[0]
		cfg.Provider = new(strings.TrimSpace(p.Provider))
		if *cfg.Provider == "" {
			return fmt.Errorf("Agent profile %q has no provider", target)
		}
		cfg.Model = profileValue(p.Model)
		cfg.ModeID = profileValue(p.ModeID)
		cfg.ThinkingOptionID = profileValue(p.ThinkingOptionID)
		cfg.SystemPrompt = profileValue(p.SystemPrompt)
		cfg.FeatureValues = p.FeatureValues
	} else if selection != nil {
		if explicit {
			return fmt.Errorf("Launch selection conflicts with explicit launch settings")
		}
		cfg.launchSelection = *selection
	}
	if cfg.Cwd == "" && workspaceID != "" {
		ws := s.findWorkspaceRecord(workspaceID)
		if ws == nil {
			return fmt.Errorf("unknown workspace: %s", workspaceID)
		}
		cwd = ws.Cwd
	}
	provider := strings.TrimSpace(derefOr(cfg.Provider, ""))
	if provider == "" {
		return fmt.Errorf("provider id is required")
	}
	resolved, err := selectProvider(provider, s.store.LoadDaemonConfig())
	if err != nil {
		return err
	}
	if cfg.ToolPolicy != nil {
		if err := checkToolPolicyProvider(resolved.Spec().Protocol); err != nil {
			return err
		}
	}
	// Reject host-owned or invalid provider options before catalog probing can launch a provider.
	if _, err := providers.EffectiveProviderOptions(provider, resolved.Config(), cfg.ProviderOptions); err != nil {
		return err
	}
	spec := resolved.Spec()
	resolveMode := s.resolveAgentMode
	if target != "" {
		resolveMode = s.resolveProfileAgentMode
	}
	if _, err := resolveMode(ctx, provider, cwd, cfg.ModeID, profileValue(caller), false); err != nil {
		return err
	}
	if cfg.Model == nil && cfg.ThinkingOptionID == nil && len(cfg.FeatureValues) == 0 {
		return nil
	}
	catalog := s.launchCatalog(ctx, cwd, resolved)
	models := catalog.Models
	modelID := derefOr(cfg.Model, "")
	modelIDs := make([]string, 0, len(models))
	for _, model := range models {
		modelIDs = append(modelIDs, model.ID)
	}
	modelID, legacyThinking := spec.ResolveModelSelection(modelID, modelIDs)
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
	if cfg.ThinkingOptionID == nil && legacyThinking != "" && slices.ContainsFunc(chosen.ThinkingOptions, func(o sdk.ThinkingOption) bool { return o.ID == legacyThinking }) {
		cfg.ThinkingOptionID = &legacyThinking
	}
	if cfg.ThinkingOptionID != nil && !slices.ContainsFunc(chosen.ThinkingOptions, func(o sdk.ThinkingOption) bool { return o.ID == *cfg.ThinkingOptionID }) {
		return fmt.Errorf("unsupported thinking option %q for %s/%s", *cfg.ThinkingOptionID, provider, chosen.ID)
	}
	if spec.Protocol == "codex-rpc" {
		values, err := providers.NormalizeCodexFeatureValues(cfg.FeatureValues, *chosen)
		if err != nil {
			return err
		}
		cfg.FeatureValues = values
	}
	features := providers.ProviderFeaturesForModel(spec, *chosen)
	features = append(features, catalog.Features...)
	for key, value := range cfg.FeatureValues {
		if spec.Protocol == "codex-rpc" && key == "service_tier" && value == "default" {
			continue
		}
		if spec.Protocol == "mock-native" {
			switch key {
			case "mockAssistantResponse":
				if _, ok := value.(string); ok {
					continue
				}
			case "mockPromptRejections":
				if _, ok := value.(float64); ok {
					continue
				}
			}
		}
		var feature *providers.FeatureDefinition
		for i := range features {
			if features[i].ID == key {
				feature = &features[i]
				break
			}
		}
		if feature == nil {
			return fmt.Errorf("unsupported feature %q for %s/%s", key, provider, chosen.ID)
		}
		switch feature.Kind {
		case "select":
			selected, ok := value.(string)
			if !ok || !slices.ContainsFunc(feature.Options, func(option sdk.ThinkingOption) bool { return option.ID == selected }) {
				return fmt.Errorf("unsupported value for feature %q on %s/%s", key, provider, chosen.ID)
			}
		default:
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("feature %q requires a boolean", key)
			}
		}
	}
	return nil
}

// Listing models and validating a launch must agree on project discovery and overrides.
func (s *Server) launchCatalog(ctx context.Context, cwd string, resolved providers.ResolvedProvider) providers.ProviderCatalog {
	spec, providerCfg := resolved.Spec(), resolved.Config()
	prov := spec.ID
	var catalog providers.ProviderCatalog
	switch spec.Protocol {
	case "acp":
		if resolved.HasCommand() && providerCfg["enabled"] != false {
			catalog = s.probeCatalog(ctx, prov, providerCfg, cwd)
		}
	case "claude-stream":
		// Only saved provider settings may select a directory on the host.
		catalog.Models = providers.ClaudeModelsWithSettings(providerCfg)
	default:
		catalog = s.probeCatalog(ctx, prov, providerCfg, cwd)
	}
	models := catalog.Models
	if len(models) == 0 {
		models = spec.Models
	}
	// `models` in a provider override replaces the catalog; ignoring it listed only the generic
	// "<id> Default" row, so a profile with a fixed model list could not be selected at all.
	catalog.Models = providers.MergeProviderModels(prov, providerCfg, models)
	return catalog
}
