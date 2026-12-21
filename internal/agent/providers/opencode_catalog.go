package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type openCodeV2Model struct {
	ProviderID string `json:"providerID"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Limit      struct {
		Context int `json:"context"`
	} `json:"limit"`
	Variants []struct {
		ID string `json:"id"`
	} `json:"variants"`
	Capabilities struct {
		Input []string `json:"input"`
		Tools bool     `json:"tools"`
	} `json:"capabilities"`
}

type openCodeV2Agent struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
	Hidden      bool   `json:"hidden"`
}

// ProbeOpenCodeCatalog reads the same live model, provider and agent catalog used by OpenCode v2
// sessions. It shares the daemon's OpenCode server pool so discovery sees the same config and auth.
func ProbeOpenCodeCatalog(ctx context.Context, homeDir, command string, commandArgs []string, cwd string, env []string) ProviderCatalog {
	command = strings.TrimSpace(command)
	if command == "" {
		command = "opencode"
	}
	pool := sharedOpenCodePool(homeDir, command, commandArgs, openCodePoolEnv(env))
	serverURL := openCodeCatalogEnv(env, "OPENCODE_SERVER_URL")
	if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
		serverURL = command
	}
	var server *OpenCodeServer
	if serverURL != "" {
		server = pool.AcquireExisting(serverURL)
	} else {
		version, err := pool.ProbeVersion(ctx)
		if err != nil || version != 2 {
			return ProviderCatalog{Models: probeOpenCodeModels(ctx, command, commandArgs, cwd, env)}
		}
		server, err = pool.Acquire(ctx)
		if err != nil {
			return ProviderCatalog{Models: probeOpenCodeModels(ctx, command, commandArgs, cwd, env)}
		}
	}
	if server == nil {
		if serverURL != "" {
			return ProviderCatalog{ModelsProvided: true, ModesProvided: true, Error: "OpenCode external server catalog unavailable"}
		}
		return ProviderCatalog{Models: probeOpenCodeModels(ctx, command, commandArgs, cwd, env)}
	}
	if server.Version == 1 {
		return ProviderCatalog{Models: probeOpenCodeModels(ctx, command, commandArgs, cwd, env)}
	}
	password := server.Password
	if password == "" {
		password = openCodeCatalogEnv(env, "OPENCODE_SERVER_PASSWORD")
	}
	client := newOpenCodeHTTPClient(password)
	location := "?directory=" + url.QueryEscape(cwd)

	var models []openCodeV2Model
	var providerData json.RawMessage
	var agents []openCodeV2Agent
	if fetchOpenCodeV2Catalog(ctx, client, server.URL+"/api/model"+location, &models) != nil ||
		fetchOpenCodeV2Catalog(ctx, client, server.URL+"/api/provider"+location, &providerData) != nil {
		if serverURL != "" {
			return ProviderCatalog{ModelsProvided: true, ModesProvided: true, Error: "OpenCode external server catalog unavailable"}
		}
		return ProviderCatalog{Models: probeOpenCodeModels(ctx, command, commandArgs, cwd, env)}
	}
	if err := fetchOpenCodeV2Catalog(ctx, client, server.URL+"/api/agent"+location, &agents); err != nil {
		return ProviderCatalog{Error: err.Error()}
	}
	return mapOpenCodeV2Catalog(models, providerData, agents)
}

func mapOpenCodeV2Catalog(models []openCodeV2Model, providerData json.RawMessage, agents []openCodeV2Agent) ProviderCatalog {
	catalog := ProviderCatalog{
		Models: make([]sdk.CatalogModel, 0, len(models)), Modes: make([]ModeDefinition, 0, len(agents)),
		ModelsProvided: true, ModesProvided: true,
	}
	if !openCodeCatalogHasProviders(providerData) {
		return ProviderCatalog{Error: "OpenCode has no connected providers. Authenticate using opencode auth login."}
	}
	for _, model := range models {
		if !model.Enabled || model.ID == "" || model.ProviderID == "" {
			continue
		}
		metadata := map[string]any{
			"providerId":          model.ProviderID,
			"modelId":             model.ID,
			"supportsAttachments": containsOpenCodeValue(model.Capabilities.Input, "image"),
			"supportsToolCall":    model.Capabilities.Tools,
		}
		entry := sdk.CatalogModel{
			ID: model.ProviderID + "/" + model.ID, Label: model.Name, Provider: "opencode",
			IsSelectable: true, Metadata: metadata, ContextWindowMaxTokens: model.Limit.Context,
		}
		if len(model.Variants) > 0 {
			entry.ThinkingOptions = append(entry.ThinkingOptions, sdk.ThinkingOption{ID: "default", Label: "Default", IsDefault: true})
			for _, variant := range model.Variants {
				if variant.ID == "" || variant.ID == "default" {
					continue
				}
				entry.ThinkingOptions = append(entry.ThinkingOptions, sdk.ThinkingOption{ID: variant.ID, Label: variant.ID})
			}
			entry.DefaultThinkingOptionID = "default"
		}
		catalog.Models = append(catalog.Models, entry)
	}
	for _, agent := range agents {
		if agent.Hidden || agent.Mode == "subagent" || agent.ID == "" {
			continue
		}
		catalog.Modes = append(catalog.Modes, ModeDefinition{ID: agent.ID, Label: agent.Name, Description: agent.Description})
	}
	return catalog
}

func openCodeCatalogEnv(env []string, key string) string {
	return providerEnvironmentValue(env, key)
}

func openCodeCatalogHasProviders(raw json.RawMessage) bool {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) == nil {
		return len(entries) > 0
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) == nil {
		return len(object) > 0
	}
	return false
}

func fetchOpenCodeV2Catalog(ctx context.Context, client *http.Client, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("OpenCode catalog %s: %s: %s", endpoint, resp.Status, strings.TrimSpace(string(body)))
	}
	var envelope json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return err
	}
	var wrapped struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(envelope, &wrapped) == nil && len(wrapped.Data) > 0 {
		envelope = wrapped.Data
	}
	return json.Unmarshal(envelope, out)
}

func containsOpenCodeValue(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}
