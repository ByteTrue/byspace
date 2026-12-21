package providers

import (
	"context"
	"encoding/json"

	"github.com/ByteTrue/byspace/internal/agent/msp"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type museCatalogResponse struct {
	Models []struct {
		ModelID                string   `json:"modelId"`
		ProviderID             string   `json:"providerId"`
		DisplayLabel           string   `json:"displayLabel"`
		IsDefault              bool     `json:"isDefault"`
		ContextLimit           int      `json:"contextLimit"`
		Variants               []string `json:"variants"`
		DefaultReasoningEffort string   `json:"defaultReasoningEffort"`
	} `json:"models"`
}

func mapMuseCatalog(spec ProviderSpec, response museCatalogResponse) ProviderCatalog {
	models := make([]sdk.CatalogModel, 0, len(response.Models))
	for _, model := range response.Models {
		if model.ModelID == "" {
			continue
		}
		providerID := model.ProviderID
		if providerID == "" {
			providerID = spec.ID
		}
		entry := sdk.CatalogModel{ID: providerID + "/" + model.ModelID, Label: model.DisplayLabel, Provider: spec.ID, IsDefault: model.IsDefault, IsSelectable: true, ContextWindowMaxTokens: model.ContextLimit, Metadata: map[string]any{"providerId": providerID, "modelId": model.ModelID}}
		for _, effort := range model.Variants {
			entry.ThinkingOptions = append(entry.ThinkingOptions, sdk.ThinkingOption{ID: effort, Label: effort, IsDefault: effort == model.DefaultReasoningEffort})
		}
		entry.DefaultThinkingOptionID = model.DefaultReasoningEffort
		if len(entry.ThinkingOptions) == 0 && entry.DefaultThinkingOptionID != "" {
			entry.ThinkingOptions = append(entry.ThinkingOptions, sdk.ThinkingOption{ID: entry.DefaultThinkingOptionID, Label: entry.DefaultThinkingOptionID, IsDefault: true})
		}
		models = append(models, entry)
	}
	return ProviderCatalog{Models: models, ModelsProvided: true, Modes: spec.Modes, ModesProvided: true}
}

func ProbeMuseCatalog(ctx context.Context, cfg LaunchConfig) ProviderCatalog {
	cfg, err := effectiveLaunchConfig(cfg)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	args, err := museLaunchArgs(argv[1:], cfg.ProviderOptions)
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	args = append(args, "serve")
	conn, err := msp.Start(msp.LaunchOptions{Command: command, Args: args, Cwd: cfg.Cwd, Env: cfg.Env})
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	defer conn.Close()
	if err = conn.Initialize(ctx); err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	raw, err := conn.Request(ctx, "model/list", map[string]any{})
	if err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	var response museCatalogResponse
	if err = json.Unmarshal(raw, &response); err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	return mapMuseCatalog(spec, response)
}
