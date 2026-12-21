package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type openCodeV1Model struct {
	Name       string                     `json:"name"`
	Variants   map[string]json.RawMessage `json:"variants"`
	Attachment bool                       `json:"attachment"`
	Reasoning  bool                       `json:"reasoning"`
	ToolCall   bool                       `json:"tool_call"`
	Limit      struct {
		Context int `json:"context"`
	} `json:"limit"`
}

type openCodeV1Provider struct {
	ID     string                     `json:"id"`
	Name   string                     `json:"name"`
	Source string                     `json:"source"`
	Models map[string]openCodeV1Model `json:"models"`
}

type openCodeV1Providers struct {
	All       []openCodeV1Provider `json:"all"`
	Connected []string             `json:"connected"`
}

type openCodeV1Agent struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
	Hidden      bool   `json:"hidden"`
}

func readOpenCodeV1Catalog(ctx context.Context, client *http.Client, serverURL, cwd string) (ProviderCatalog, error) {
	location := "?directory=" + url.QueryEscape(cwd)
	var providers openCodeV1Providers
	if err := fetchOpenCodeV2Catalog(ctx, client, serverURL+"/provider"+location, &providers); err != nil {
		return ProviderCatalog{}, err
	}
	var agents []openCodeV1Agent
	if err := fetchOpenCodeV2Catalog(ctx, client, serverURL+"/agent"+location, &agents); err != nil {
		return ProviderCatalog{}, err
	}
	catalog := ProviderCatalog{Models: []sdk.CatalogModel{}, Modes: []ModeDefinition{}, ModelsProvided: true, ModesProvided: true}
	for _, provider := range providers.All {
		if !slices.Contains(providers.Connected, provider.ID) && provider.Source != "api" {
			continue
		}
		ids := make([]string, 0, len(provider.Models))
		for id := range provider.Models {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			model := provider.Models[id]
			entry := sdk.CatalogModel{ID: provider.ID + "/" + id, Label: model.Name, Provider: "opencode", IsSelectable: true, ContextWindowMaxTokens: model.Limit.Context,
				Metadata: map[string]any{"providerId": provider.ID, "providerName": provider.Name, "modelId": id, "supportsAttachments": model.Attachment, "supportsReasoning": model.Reasoning, "supportsToolCall": model.ToolCall}}
			if len(model.Variants) > 0 {
				entry.ThinkingOptions = []sdk.ThinkingOption{{ID: "default", Label: "Default", IsDefault: true}}
				entry.DefaultThinkingOptionID = "default"
				variants := make([]string, 0, len(model.Variants))
				for variant := range model.Variants {
					if variant != "default" && strings.TrimSpace(variant) != "" {
						variants = append(variants, variant)
					}
				}
				slices.Sort(variants)
				for _, variant := range variants {
					entry.ThinkingOptions = append(entry.ThinkingOptions, sdk.ThinkingOption{ID: variant, Label: variant})
				}
			}
			catalog.Models = append(catalog.Models, entry)
		}
	}
	for _, agent := range agents {
		if agent.Name == "" || agent.Hidden || agent.Mode == "subagent" {
			continue
		}
		catalog.Modes = append(catalog.Modes, ModeDefinition{ID: agent.Name, Label: strings.ToUpper(agent.Name[:1]) + agent.Name[1:], Description: agent.Description})
	}
	var config struct {
		DefaultAgent string `json:"default_agent"`
	}
	if fetchOpenCodeV2Catalog(ctx, client, serverURL+"/config"+location, &config) == nil {
		for _, mode := range catalog.Modes {
			if mode.ID == config.DefaultAgent {
				catalog.DefaultModeID = mode.ID
				break
			}
		}
	}
	if len(catalog.Models) == 0 {
		catalog.Error = "OpenCode has no connected providers. Authenticate using opencode auth login."
	}
	return catalog, nil
}
