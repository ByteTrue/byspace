package providers

import (
	"context"
	"os"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ProviderCatalog is the model and mode metadata discovered from a provider runtime.
type ProviderCatalog struct {
	Models         []sdk.CatalogModel
	Modes          []ModeDefinition
	Features       []FeatureDefinition
	Error          string
	ModelsProvided bool
	ModesProvided  bool
}

// FetchACPProviderCatalog starts a disposable ACP session and snapshots its negotiated catalogs.
func FetchACPProviderCatalog(ctx context.Context, providerID string, providerConfig map[string]any, cwd string) (ProviderCatalog, error) {
	if cwd == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ProviderCatalog{}, err
		}
		cwd = home
	}
	spec, _ := ProviderSpecForLaunch(providerID, providerConfig)
	session, err := startACPSession(ctx, LaunchConfig{
		Provider: providerID, ProviderConfig: providerConfig, Cwd: cwd,
		Env: acpCatalogEnvironment(providerConfig),
	}, spec, "")
	if err != nil {
		return ProviderCatalog{}, err
	}
	defer session.Close()

	session.mu.Lock()
	catalog := ProviderCatalog{
		Models: make([]sdk.CatalogModel, 0, len(session.nativeModels)),
		Modes:  append([]ModeDefinition(nil), session.nativeModes...),
	}
	defaultModelID := session.model
	modelOptionMetadata := acpModelConfigMetadata(session.configOptions)
	thinkingChoices := acpOption(session.configOptions, "thought_level").choices
	currentThinking := session.thinking
	nativeModels := append([]sdk.Model(nil), session.nativeModels...)
	modeOption := acpOption(session.configOptions, "model")
	originalMode := session.modeID
	originalOptions := append([]any(nil), session.configOptions...)
	for _, model := range nativeModels {
		catalog.Models = append(catalog.Models, sdk.CatalogModel{
			ID: model.ID, Label: model.Name, Provider: providerID,
			IsDefault:    model.ID == defaultModelID || defaultModelID == "" && len(catalog.Models) == 0,
			IsSelectable: true,
		})
	}
	if len(catalog.Models) == 0 {
		for _, choice := range acpOption(session.configOptions, "model").choices {
			catalog.Models = append(catalog.Models, sdk.CatalogModel{
				ID: choice.ID, Label: choice.Label, Description: choice.Description, Provider: providerID,
				IsDefault: choice.ID == defaultModelID, IsSelectable: true,
			})
		}
	}
	if len(catalog.Modes) == 0 {
		catalog.Modes = acpOption(session.configOptions, "mode").choices
	}
	session.mu.Unlock()

	for i := range catalog.Models {
		model := &catalog.Models[i]
		metadata := modelMetadataForACP(nativeModels, model.ID)
		if metadata == nil {
			metadata = modelOptionMetadata[model.ID]
		}
		model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingFromMetadata(
			metadata, model.ID == defaultModelID, thinkingChoices, currentThinking,
		)
	}

	// Antigravity (agy) and Kimi expose thought_level only for the selected model. Their
	// advertised model metadata does not carry the complete catalog, so probe each model in the
	// disposable catalog session and collect the resulting selector options.
	if (providerID == "antigravity" || providerID == "agy" || providerID == "kimi") && modeOption.id != "" {
		for i := range catalog.Models {
			model := &catalog.Models[i]
			if model.ID == defaultModelID || model.ID == "" {
				continue
			}
			if err := session.setConfigOptionValue(ctx, "model", model.ID); err != nil {
				continue
			}
			session.mu.Lock()
			choices := acpOption(session.configOptions, "thought_level").choices
			current := acpOption(session.configOptions, "thought_level").current
			session.mu.Unlock()
			model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingOptions(choices, current)
		}
		if defaultModelID != "" {
			_ = session.setConfigOptionValue(ctx, "model", defaultModelID)
		}
		if currentThinking != "" {
			_ = session.setConfigOptionValue(ctx, "thought_level", currentThinking)
		}
		session.mu.Lock()
		session.model = defaultModelID
		session.modeID = originalMode
		session.thinking = currentThinking
		session.configOptions = originalOptions
		session.mu.Unlock()
	}
	if providerID == "cursor" {
		if cursorModels, err := fetchCursorACPModels(ctx, session, defaultModelID); err == nil && len(cursorModels) > 0 {
			catalog.Models = cursorModels
		}
	}
	catalog.Features = acpFeaturesForProvider(providerID, originalOptions)
	return catalog, nil
}

func fetchCursorACPModels(ctx context.Context, session *ACPSession, defaultModelID string) ([]sdk.CatalogModel, error) {
	response, err := session.rpcCall(ctx, "cursor/list_available_models", map[string]any{})
	if err != nil {
		return nil, err
	}
	entries, _ := response["models"].([]any)
	return mapCursorACPModels(entries, defaultModelID), nil
}

func mapCursorACPModels(entries []any, defaultModelID string) []sdk.CatalogModel {
	models := make([]sdk.CatalogModel, 0, len(entries))
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		id, _ := entry["value"].(string)
		if id == "" {
			continue
		}
		name, _ := entry["name"].(string)
		if name == "" {
			name = id
		}
		model := sdk.CatalogModel{ID: id, Label: name, Provider: "cursor", IsSelectable: true, IsDefault: id == defaultModelID}
		configOptions, _ := entry["configOptions"].([]any)
		thinking := acpOption(configOptions, "thought_level")
		model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingOptions(thinking.choices, thinking.current)
		models = append(models, model)
	}
	return models
}

func acpFeaturesForProvider(providerID string, options []any) []FeatureDefinition {
	if providerID != "copilot" && providerID != "cursor" {
		return nil
	}
	category, id, label, description := "_agent", "agent", "Agent", "Use a Copilot custom agent profile"
	if providerID == "cursor" {
		category, id, label, description = "fast", "fast", "Cursor Fast Mode", "Select Cursor fast mode"
	}
	selection := acpOption(options, category)
	if selection.id == "" || len(selection.choices) == 0 {
		return nil
	}
	choices := make([]sdk.ThinkingOption, 0, len(selection.choices))
	for _, choice := range selection.choices {
		choices = append(choices, sdk.ThinkingOption{ID: choice.ID, Label: choice.Label, Description: choice.Description})
	}
	var current any
	if selection.current != "" {
		current = selection.current
	}
	return []FeatureDefinition{{
		ID: id, Label: label, Description: description,
		Kind: "select", DefaultValue: current, Options: choices,
	}}
}

func modelMetadataForACP(models []sdk.Model, modelID string) map[string]any {
	for _, model := range models {
		if model.ID == modelID {
			return model.Metadata
		}
	}
	return nil
}

func acpCatalogEnvironment(providerConfig map[string]any) []string {
	env := acpConformanceEnvironment(providerConfig)
	filtered := env[:0]
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if name == "NO_BROWSER" || runtime.GOOS == "windows" && strings.EqualFold(name, "NO_BROWSER") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return append(filtered, "NO_BROWSER=true")
}
