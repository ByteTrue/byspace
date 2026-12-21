package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func accountUsageError(provider string, err error, previous providers.AccountUsage) providers.AccountUsage {
	label := map[string]string{"omp": "Oh My Pi", "muse": "Muse Code"}[provider]
	if label == "" {
		label = provider
	}
	message := err.Error()
	result := providers.AccountUsage{Provider: provider, DisplayName: label, Status: "error", PlanLabel: nil, Windows: []providers.AccountUsageWindow{}, Error: &message}
	if previous.Provider != "" {
		previous.LastSuccessful = nil
		result.LastSuccessful = &previous
	}
	return result
}

func accountUsageUnavailable(provider string, err error) providers.AccountUsage {
	label := map[string]string{"omp": "Oh My Pi", "muse": "Muse Code"}[provider]
	if label == "" {
		label = provider
	}
	message := err.Error()
	return providers.AccountUsage{Provider: provider, DisplayName: label, Status: "unavailable", PlanLabel: nil, Windows: []providers.AccountUsageWindow{}, Error: &message}
}

func (s *Server) listProviderAccountUsage(ctx context.Context) []providers.AccountUsage {
	config := s.store.LoadDaemonConfig()
	configured, _ := config["providers"].(map[string]any)
	ids := []string{"omp", "muse"}
	result := make([]providers.AccountUsage, 0, len(ids))
	for _, id := range ids {
		cfg, _ := configured[id].(map[string]any)
		// Optional providers are only part of the account surface once configured or running.
		active := false
		s.mu.Lock()
		for _, agent := range s.agents {
			if agent.recordSnapshot().Provider == id {
				active = true
				break
			}
		}
		s.mu.Unlock()
		if cfg == nil && !active {
			continue
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		usage, err := providers.FetchAccountUsage(fetchCtx, providers.LaunchConfig{
			Provider:       id,
			ProviderConfig: cfg,
			Cwd:            s.homeDir,
			Env:            s.agentEnv(store.AgentRecord{Provider: id}),
		})
		cancel()
		if err == nil {
			usage.FetchedAt = stringPointer(time.Now().UTC().Format(time.RFC3339Nano))
			s.accountUsageMu.Lock()
			usage.LastSuccessful = nil
			s.accountUsageLastSuccessful[id] = usage
			s.accountUsageMu.Unlock()
			result = append(result, usage)
			continue
		}
		s.accountUsageMu.Lock()
		previous := s.accountUsageLastSuccessful[id]
		s.accountUsageMu.Unlock()
		if cfg == nil {
			result = append(result, accountUsageUnavailable(id, fmt.Errorf("%s credentials are not configured", usageDisplayName(id))))
		} else {
			result = append(result, accountUsageError(id, err, previous))
		}
	}
	return result
}

func usageDisplayName(id string) string {
	switch strings.TrimSpace(id) {
	case "omp":
		return "Oh My Pi"
	case "muse":
		return "Muse Code"
	default:
		return id
	}
}

func stringPointer(value string) *string { return &value }
