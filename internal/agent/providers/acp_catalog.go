package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ProviderCatalog is the model and mode metadata discovered from a provider runtime.
type ProviderCatalog struct {
	Models         []sdk.CatalogModel
	Modes          []ModeDefinition
	DefaultModeID  string
	Features       []FeatureDefinition
	Error          string
	ModelsProvided bool
	ModesProvided  bool
}

// FetchACPProviderCatalog starts a disposable ACP session and snapshots its negotiated catalogs.
func FetchACPProviderCatalog(ctx context.Context, providerID string, providerConfig map[string]any, cwd string) (ProviderCatalog, error) {
	spec, _, err := ProviderSpecForLaunch(providerID, providerConfig)
	if err != nil {
		return ProviderCatalog{}, err
	}
	preset := spec.acpPreset
	if preset == "hoplite" && strings.TrimSpace(cwd) == "" {
		return ProviderCatalog{Models: []sdk.CatalogModel{}, Modes: []ModeDefinition{}, ModelsProvided: true, ModesProvided: true}, nil
	}
	if cwd == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ProviderCatalog{}, err
		}
		cwd = home
	}
	launch := LaunchConfig{
		Provider: providerID, ProviderConfig: providerConfig, Cwd: cwd,
		Env: acpCatalogEnvironment(providerConfig),
	}
	spec, command, _, err := resolveProviderLaunch(launch)
	if err != nil {
		return ProviderCatalog{}, err
	}
	session, err := startACPSession(ctx, launch, spec, command)
	if err != nil {
		return ProviderCatalog{}, err
	}
	defer session.Close()

	session.mu.Lock()
	catalog := ProviderCatalog{
		Models:        make([]sdk.CatalogModel, 0, len(session.nativeModels)),
		Modes:         append([]ModeDefinition{}, session.nativeModes...),
		ModesProvided: session.nativeModesProvided,
	}
	defaultModelID := session.model
	modelOptionMetadata := acpModelConfigMetadata(session.configOptions)
	thinkingChoices := acpOption(session.configOptions, "thought_level").choices
	currentThinking := session.thinking
	nativeModels := append([]sdk.Model(nil), session.nativeModels...)
	modelOption := acpOption(session.configOptions, "model")
	modelChoices := session.modelChoicesLocked()
	// Kimi's sole model already has session options; its setter may not exist.
	probeModels := preset != "kimi" || len(modelChoices) > 1
	perModelThinking := acpPerModelThinking(preset) && modelOption.hasChoices && probeModels
	originalOptions := append([]any(nil), session.configOptions...)
	for _, choice := range modelChoices {
		catalog.Models = append(catalog.Models, sdk.CatalogModel{
			ID: choice.ID, Label: choice.Label, Description: choice.Description, Provider: providerID,
			IsDefault:    choice.ID == defaultModelID || defaultModelID == "" && len(catalog.Models) == 0,
			IsSelectable: true,
		})
	}
	if len(catalog.Modes) == 0 {
		catalog.Modes = acpOption(session.configOptions, "mode").choices
	}
	if preset == "hermes" {
		catalog.Modes = session.hermesModesLocked()
	}
	if preset == "mistral-vibe" {
		decorateVibeModes(catalog.Modes)
	}
	session.mu.Unlock()

	for i := range catalog.Models {
		model := &catalog.Models[i]
		if perModelThinking {
			continue
		}
		metadata := modelOptionMetadata[model.ID]
		if !modelOption.hasChoices {
			metadata = modelMetadataForACP(nativeModels, model.ID)
		}
		model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingFromMetadata(
			metadata, model.ID == defaultModelID, thinkingChoices, currentThinking,
		)
	}

	// Antigravity (agy) and Kimi expose thought_level only for the selected model. Their
	// advertised model metadata does not carry the complete catalog, so probe each model in the
	// disposable catalog session and collect the resulting selector options.
	if perModelThinking {
		for i := range catalog.Models {
			model := &catalog.Models[i]
			session.mu.Lock()
			selectedModelID := acpOption(session.configOptions, "model").current
			session.mu.Unlock()
			if preset == "kimi" || model.ID != selectedModelID {
				if _, err := session.SetModel(ctx, providerID, model.ID); err != nil {
					interrupted := ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
					if preset == "kimi" && !interrupted {
						// Kimi permits per-model rejection. Keep its other advertised models
						// and leave the rejected model without borrowed thinking options.
						if model.ID == defaultModelID {
							model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingOptions(thinkingChoices, currentThinking)
						}
						continue
					}
					// Preserve the advertised models for launch validation while returning the
					// error to catalog callers. A rejected probe is not a complete catalog.
					if model.ID == defaultModelID {
						model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingOptions(thinkingChoices, currentThinking)
					}
					return catalog, fmt.Errorf("discover thinking options for model %q: %w", model.ID, err)
				}
			}
			session.mu.Lock()
			choices := acpOption(session.configOptions, "thought_level").choices
			current := acpOption(session.configOptions, "thought_level").current
			session.mu.Unlock()
			model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingOptions(choices, current)
		}
		if isAntigravity(preset) && defaultModelID != "" {
			session.mu.Lock()
			selectedModelID := acpOption(session.configOptions, "model").current
			session.mu.Unlock()
			if selectedModelID != defaultModelID {
				if _, err := session.SetModel(ctx, providerID, defaultModelID); err != nil {
					return catalog, fmt.Errorf("restore opening model %q: %w", defaultModelID, err)
				}
			}
		}
	}
	if preset == "cursor" {
		cursorModels, err := fetchCursorACPModels(ctx, session, defaultModelID)
		if err != nil {
			catalog.Error = cursorCatalogError(err).Error()
		} else if len(cursorModels) > 0 {
			catalog.Models = cursorModels
		} else {
			catalog.Error = "Cursor model catalog returned no models. Check that the Cursor CLI is installed and signed in."
		}
	}
	if isAntigravity(preset) {
		catalog.Modes = agyModes(catalog.Modes)
	}
	// A successful probe may omit the modes block. Only a preset's declared
	// inventory (including an explicitly modeless preset) can fill that gap.
	// Never publish the generic ACP placeholder or replace a negotiated empty list.
	if !catalog.ModesProvided && len(catalog.Modes) == 0 && (!spec.genericACP || len(spec.Modes) == 0) {
		catalog.Modes = spec.Modes
		catalog.ModesProvided = true
	}
	if preset == "goose" {
		catalog = session.gooseCatalog(ctx, catalog)
	}
	catalog.Features = acpFeaturesForProvider(preset, originalOptions)
	return catalog, nil
}

type acpRPCError struct {
	Code    int
	Message string
}

func (e *acpRPCError) Error() string { return fmt.Sprintf("acp rpc error (%d): %s", e.Code, e.Message) }

func cursorCatalogError(err error) error {
	var rpcErr *acpRPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32601 {
		return fmt.Errorf("Update Cursor CLI: this version does not support cursor/list_available_models: %w", err)
	}
	return fmt.Errorf("Cursor model catalog failed: %w", err)
}

func fetchCursorACPModels(ctx context.Context, session *ACPSession, defaultModelID string) ([]sdk.CatalogModel, error) {
	response, err := session.rpcCall(ctx, "cursor/list_available_models", map[string]any{})
	if err != nil {
		return nil, err
	}
	entries, _ := response["models"].([]any)
	return mapCursorACPModels(session.provider, entries, defaultModelID), nil
}

func mapCursorACPModels(provider string, entries []any, defaultModelID string) []sdk.CatalogModel {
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
		model := sdk.CatalogModel{ID: id, Label: name, Provider: provider, IsSelectable: true, IsDefault: id == defaultModelID}
		configOptions, _ := entry["configOptions"].([]any)
		thinking := acpOption(configOptions, "thought_level")
		model.ThinkingOptions, model.DefaultThinkingOptionID = acpThinkingOptions(thinking.choices, thinking.current)
		models = append(models, model)
	}
	return models
}

func acpFeaturesForProvider(providerID string, options []any) []FeatureDefinition {
	features := []FeatureDefinition{}
	if providerID != "copilot" && providerID != "cursor" && providerID != "hermes" && !isAntigravity(providerID) {
		features = append(features, FeatureDefinition{
			ID: acpAutoAcceptFeatureID, Label: "Auto Accept",
			Description: "Automatically approves ACP permission prompts.", Kind: "toggle", DefaultValue: false,
		})
	}
	category, id, label, description := "", "", "", ""
	switch providerID {
	case "copilot":
		category, id, label, description = "_agent", "agent", "Agent", "Use a Copilot custom agent profile"
	case "cursor":
		category, id, label, description = "fast", "fast", "Cursor Fast Mode", "Select Cursor fast mode"
	default:
		return features
	}
	selection := acpOption(options, category)
	if selection.id == "" || len(selection.choices) == 0 {
		return features
	}
	choices := make([]sdk.ThinkingOption, 0, len(selection.choices))
	for _, choice := range selection.choices {
		if providerID == "copilot" && (choice.ID == "" || choice.ID == "default") {
			choice.ID = ""
			choice.Label = "Default"
		}
		choices = append(choices, sdk.ThinkingOption{ID: choice.ID, Label: choice.Label, Description: choice.Description})
	}
	if providerID == "copilot" && !slices.ContainsFunc(choices, func(choice sdk.ThinkingOption) bool { return choice.ID == "" }) {
		choices = append(choices, sdk.ThinkingOption{ID: "", Label: "Default"})
	}
	var current any
	if selection.current != "" {
		current = selection.current
	}
	return append(features, FeatureDefinition{
		ID: id, Label: label, Description: description,
		Kind: "select", DefaultValue: current, Options: choices,
	})
}

func acpFeatureSelections(providerID string, options []any) map[string]any {
	values := make(map[string]any)
	for _, feature := range acpFeaturesForProvider(providerID, options) {
		if feature.Kind != "select" {
			continue
		}
		if value, ok := feature.DefaultValue.(string); ok {
			values[feature.ID] = value
		} else {
			values[feature.ID] = ""
		}
	}
	return values
}

func equalACPFeatureSelections(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if other, exists := b[key]; !exists || other != value {
			return false
		}
	}
	return true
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
