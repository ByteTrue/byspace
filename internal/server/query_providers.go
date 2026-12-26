package server

import (
	"context"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func (q *queryPort) agentProfiles(target string) ([]agentProfile, error) {
	return q.s.agentProfiles(target)
}

func (q *queryPort) providerEntries() []map[string]any {
	catalog := q.s.buildCatalog(q.s.store.LoadDaemonConfig(), nil)
	if catalog == nil {
		return nil
	}
	return catalog.entries
}

func (q *queryPort) providerConfig(providerID string) map[string]any {
	return q.s.providerConfigFor(providerID)
}

func (q *queryPort) providerAvailability(ctx context.Context) []providerAvailability {
	return q.s.listProviderAvailability(ctx)
}

func (q *queryPort) providerModels(ctx context.Context, providerID, cwd string) ([]any, error) {
	config := q.s.store.LoadDaemonConfig()
	resolved, err := resolveCatalogProvider(providerID, config)
	if err != nil {
		return nil, err
	}
	catalog := q.s.launchCatalog(ctx, expandUserPath(cwd), resolved)
	return mcpJSONSlice(catalog.Models), nil
}

func (q *queryPort) providerModes(ctx context.Context, providerID, cwd string) ([]providers.ModeDefinition, error) {
	return q.s.readyProviderModes(ctx, providerID, expandUserPath(cwd))
}

func (q *queryPort) configuredProvider(providerID string) (providers.ProviderSpec, map[string]any, error) {
	return q.s.resolveConfiguredProvider(providerID)
}
