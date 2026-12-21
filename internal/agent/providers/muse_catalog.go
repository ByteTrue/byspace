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
		entry := sdk.CatalogModel{ID: model.ModelID, Label: model.DisplayLabel, Provider: spec.ID, IsDefault: model.IsDefault, IsSelectable: true, ContextWindowMaxTokens: model.ContextLimit, Metadata: map[string]any{"providerId": model.ProviderID}}
		for _, effort := range model.Variants {
			entry.ThinkingOptions = append(entry.ThinkingOptions, sdk.ThinkingOption{ID: effort, Label: effort, IsDefault: effort == model.DefaultReasoningEffort})
		}
		entry.DefaultThinkingOptionID = model.DefaultReasoningEffort
		models = append(models, entry)
	}
	return ProviderCatalog{Models: models, ModelsProvided: true, Modes: spec.Modes, ModesProvided: true}
}

func ProbeMuseCatalog(ctx context.Context, cfg LaunchConfig) ProviderCatalog {
	spec, command, argv := resolveProviderLaunch(cfg)
	args := append([]string(nil), argv[1:]...)
	args = append(args, "serve")
	conn, err := msp.Start(command, args, cfg.Cwd, cfg.Env)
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
