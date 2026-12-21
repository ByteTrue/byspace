package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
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

// ProbeOpenCodeCatalog uses the configured server's catalogs for either protocol.
// The CLI is a degraded listing only: it cannot report native names, variants or modes.
func ProbeOpenCodeCatalog(ctx context.Context, homeDir, command string, commandArgs []string, cwd string, env []string) ProviderCatalog {
	command = strings.TrimSpace(command)
	serverURL := openCodeCatalogEnv(env, "OPENCODE_SERVER_URL")
	if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
		serverURL = command
	}
	external := serverURL != ""
	password := openCodeCatalogEnv(env, "OPENCODE_SERVER_PASSWORD")
	version := 0
	if serverURL == "" {
		pool := sharedOpenCodePool(homeDir, command, commandArgs, openCodePoolEnv(env))
		server, err := pool.Acquire(ctx)
		if err != nil {
			return degradedOpenCodeCatalog(ctx, command, commandArgs, cwd, env, err)
		}
		serverURL, password, version = server.URL, server.Password, server.Version
	}
	catalog, err := readOpenCodeCatalog(ctx, newOpenCodeHTTPClient(password), strings.TrimRight(serverURL, "/"), cwd, version)
	if err != nil {
		// An external server is the selected provider, not a hint to query an
		// unrelated local installation when that server is unavailable.
		if external {
			return ProviderCatalog{ModelsProvided: true, ModesProvided: true, Error: fmt.Sprintf("OpenCode external server catalog unavailable: %v", err)}
		}
		return degradedOpenCodeCatalog(ctx, command, commandArgs, cwd, env, err)
	}
	return catalog
}

func degradedOpenCodeCatalog(ctx context.Context, command string, args []string, cwd string, env []string, cause error) ProviderCatalog {
	return ProviderCatalog{
		Models: probeOpenCodeModels(ctx, command, args, cwd, env), ModelsProvided: true, ModesProvided: true,
		Error: fmt.Sprintf("OpenCode server catalog unavailable; CLI-only listing has no native labels, variants or modes: %v", cause),
	}
}

func readOpenCodeCatalog(ctx context.Context, client *http.Client, serverURL, cwd string, version int) (ProviderCatalog, error) {
	if version == 1 {
		return readOpenCodeV1Catalog(ctx, client, serverURL, cwd)
	}
	location := "?location%5Bdirectory%5D=" + url.QueryEscape(cwd)
	var models []openCodeV2Model
	if err := fetchOpenCodeV2Catalog(ctx, client, serverURL+"/api/model"+location, &models); err != nil {
		var status *openCodeCatalogHTTPError
		if version == 0 && errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
			return readOpenCodeV1Catalog(ctx, client, serverURL, cwd)
		}
		return ProviderCatalog{}, err
	}
	var providerData json.RawMessage
	var agents []openCodeV2Agent
	if err := fetchOpenCodeV2Catalog(ctx, client, serverURL+"/api/provider"+location, &providerData); err != nil {
		return ProviderCatalog{}, err
	}
	if err := fetchOpenCodeV2Catalog(ctx, client, serverURL+"/api/agent"+location, &agents); err != nil {
		return ProviderCatalog{}, err
	}
	return mapOpenCodeV2Catalog(models, providerData, agents), nil
}

func mapOpenCodeV2Catalog(models []openCodeV2Model, providerData json.RawMessage, agents []openCodeV2Agent) ProviderCatalog {
	catalog := ProviderCatalog{
		Models: make([]sdk.CatalogModel, 0, len(models)), Modes: make([]ModeDefinition, 0, len(agents)),
		ModelsProvided: true, ModesProvided: true,
	}
	if !openCodeCatalogHasProviders(providerData) {
		return ProviderCatalog{ModelsProvided: true, ModesProvided: true, Error: "OpenCode has no connected providers. Authenticate using opencode auth login."}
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
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return strings.TrimSpace(os.Getenv(key))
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

type openCodeCatalogHTTPError struct {
	StatusCode int
	Message    string
}

func (e *openCodeCatalogHTTPError) Error() string { return e.Message }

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
		return &openCodeCatalogHTTPError{StatusCode: resp.StatusCode, Message: fmt.Sprintf("OpenCode catalog %s: %s: %s", endpoint, resp.Status, strings.TrimSpace(string(body)))}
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
