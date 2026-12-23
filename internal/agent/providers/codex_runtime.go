package providers

import (
	"context"
	"fmt"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func (s *CodexSession) ArchiveNative(ctx context.Context, archived bool) error {
	s.mu.Lock()
	threadID := s.threadID
	s.mu.Unlock()
	method := "thread/unarchive"
	if archived {
		method = "thread/archive"
	}
	_, err := s.rpcCall(ctx, method, map[string]any{"threadId": threadID})
	return err
}

func (s *CodexSession) Capabilities() sdk.AgentCapabilities {
	capabilities := capabilitiesForProtocol("codex-rpc")
	capabilities.SupportsNativeArchive = true
	capabilities.SupportsHistoryImport = true
	capabilities.SupportsNativeSubagents = true
	return capabilities
}

// ProbeCodexModels reads the installed app-server catalog without creating a thread.
func ProbeCodexModels(ctx context.Context, command, cwd string, env []string, commandArgs ...string) ([]sdk.CatalogModel, error) {
	s, err := probeCodexSessionWithArgs(ctx, command, commandArgs, cwd, env)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	return s.GetAvailableModels(ctx)
}

func (s *CodexSession) GetAvailableModels(ctx context.Context) ([]sdk.CatalogModel, error) {
	entries, err := collectCodexModelPages(ctx, func(ctx context.Context, cursor string) (map[string]any, error) {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		return s.rpcCall(ctx, "model/list", params)
	})
	if err != nil {
		return nil, err
	}
	return mapCodexCatalogModels(entries, s.supportsUnadvertisedFlex)
}

func collectCodexModelPages(ctx context.Context, fetch func(context.Context, string) (map[string]any, error)) ([]any, error) {
	entries := make([]any, 0, 32)
	seenCursors := make(map[string]struct{})
	cursor := ""
	for page := 0; page < 100; page++ {
		response, err := fetch(ctx, cursor)
		if err != nil {
			return nil, err
		}
		pageEntries, _ := response["data"].([]any)
		if len(pageEntries) == 0 && page == 0 {
			pageEntries, _ = response["models"].([]any)
		}
		entries = append(entries, pageEntries...)
		nextCursor, _ := response["nextCursor"].(string)
		if nextCursor == "" {
			return entries, nil
		}
		if _, repeated := seenCursors[nextCursor]; repeated {
			return nil, fmt.Errorf("codex model/list repeated cursor %q", nextCursor)
		}
		seenCursors[nextCursor] = struct{}{}
		cursor = nextCursor
		if page == 99 {
			return nil, fmt.Errorf("codex model/list exceeded 100 pages")
		}
	}
	return entries, nil
}

func mapCodexCatalogModels(entries []any, supportsUnadvertisedFlex bool) ([]sdk.CatalogModel, error) {
	models := make([]sdk.CatalogModel, 0, len(entries))
	seenModels := make(map[string]int, len(entries))
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		id, _ := entry["id"].(string)
		if id == "" {
			id, _ = entry["model"].(string)
		}
		if id == "" {
			continue
		}
		name, _ := entry["displayName"].(string)
		if name == "" {
			name = id
		}
		description, _ := entry["description"].(string)
		model := sdk.CatalogModel{Provider: "codex", ID: id, Label: name, Description: description, IsSelectable: true, IsDefault: entry["isDefault"] == true}
		if native, _ := entry["model"].(string); native != "" && native != id {
			model.Aliases = []string{native}
		}
		tiers, _ := entry["serviceTiers"].([]any)
		if supportsUnadvertisedFlex {
			hasFlex := false
			for _, rawTier := range tiers {
				tier, _ := rawTier.(map[string]any)
				if tier["id"] == "flex" {
					hasFlex = true
					break
				}
			}
			if !hasFlex {
				tiers = append([]any{map[string]any{"id": "flex", "name": "Flex", "description": "Slower processing, reduced usage"}}, tiers...)
			}
		}
		if len(tiers) > 0 {
			model.Metadata = map[string]any{"serviceTiers": tiers}
		}
		model.DefaultThinkingOptionID, _ = entry["defaultReasoningEffort"].(string)
		efforts, _ := entry["supportedReasoningEfforts"].([]any)
		for _, rawEffort := range efforts {
			effort, _ := rawEffort.(map[string]any)
			level, _ := effort["reasoningEffort"].(string)
			optionDescription, _ := effort["description"].(string)
			if level != "" {
				model.ThinkingOptions = append(model.ThinkingOptions, sdk.ThinkingOption{ID: level, Label: level, Description: optionDescription, IsDefault: level == model.DefaultThinkingOptionID})
			}
		}
		if index, exists := seenModels[id]; exists {
			models[index] = model
		} else {
			seenModels[id] = len(models)
			models = append(models, model)
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("codex model/list returned no models")
	}
	return models, nil
}
