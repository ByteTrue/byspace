package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

type providerUsageObservation struct {
	identity string
	usage    providers.AccountUsage
}

func accountUsageError(provider string, err error, previous providers.AccountUsage) providers.AccountUsage {
	label := usageDisplayName(provider)
	message := err.Error()
	result := providers.AccountUsage{Provider: provider, DisplayName: label, Status: "error", PlanLabel: nil, Windows: []providers.AccountUsageWindow{}, Error: &message}
	if previous.Provider != "" {
		previous.LastSuccessful = nil
		result.LastSuccessful = &previous
	}
	return result
}

func accountUsageUnavailable(provider string, err error) providers.AccountUsage {
	label := usageDisplayName(provider)
	message := err.Error()
	return providers.AccountUsage{Provider: provider, DisplayName: label, Status: "unavailable", PlanLabel: nil, Windows: []providers.AccountUsageWindow{}, Error: &message}
}

// Manual usage is scoped to the resolved provider, protocol, launcher and environment.
// Only the digest is retained; environment values never enter a usage report.
func usageScope(cfg providers.LaunchConfig) (string, error) {
	if _, _, _, err := providers.ProviderCommandForLaunch(cfg); err != nil {
		return "", err
	}
	return providerLaunchIdentity(cfg), nil
}

func (s *Server) listProviderAccountUsage(ctx context.Context) []providers.AccountUsage {
	config := s.store.LoadDaemonConfig()
	configured := providersFromConfig(config)
	ids := []string{"omp", "muse"}
	result := s.observedCodexAccountUsage()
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
		if cfg["enabled"] == false {
			s.accountUsageMu.Lock()
			delete(s.accountUsageLastSuccessful, id)
			s.accountUsageMu.Unlock()
			result = append(result, accountUsageUnavailable(id, fmt.Errorf("provider %s is disabled", id)))
			continue
		}
		launch := providers.LaunchConfig{
			Provider: id, ProviderConfig: cfg, Cwd: s.homeDir,
			Env: s.agentEnv(store.AgentRecord{Provider: id}),
		}
		identity, scopeErr := usageScope(launch)
		if scopeErr != nil {
			s.accountUsageMu.Lock()
			delete(s.accountUsageLastSuccessful, id)
			s.accountUsageMu.Unlock()
			result = append(result, accountUsageError(id, scopeErr, providers.AccountUsage{}))
			continue
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		usage, err := providers.FetchAccountUsage(fetchCtx, launch)
		cancel()
		if err == nil {
			usage.FetchedAt = stringPointer(time.Now().UTC().Format(time.RFC3339Nano))
			s.accountUsageMu.Lock()
			usage.LastSuccessful = nil
			s.accountUsageLastSuccessful[id] = providerUsageObservation{identity: identity, usage: usage}
			s.accountUsageMu.Unlock()
			result = append(result, usage)
			continue
		}
		s.accountUsageMu.Lock()
		previous := providers.AccountUsage{}
		if observation := s.accountUsageLastSuccessful[id]; observation.identity == identity {
			previous = observation.usage
		}
		s.accountUsageMu.Unlock()
		if cfg == nil {
			result = append(result, accountUsageUnavailable(id, fmt.Errorf("%s credentials are not configured", usageDisplayName(id))))
		} else {
			result = append(result, accountUsageError(id, err, previous))
		}
	}
	return result
}

// observedCodexAccountUsage never launches or polls a provider. Each process is a distinct
// observation source, even when its plan and quota happen to match another process.
func (s *Server) observedCodexAccountUsage() []providers.AccountUsage {
	type source struct {
		snapshot store.AgentRecord
		observer providers.AccountUsageObserver
	}
	s.mu.Lock()
	var sources []source
	for _, agent := range s.agents {
		if observer, ok := agent.session.(providers.AccountUsageObserver); ok {
			sources = append(sources, source{agent.recordSnapshot(), observer})
		}
	}
	s.mu.Unlock()
	sort.Slice(sources, func(i, j int) bool { return sources[i].snapshot.ID < sources[j].snapshot.ID })
	result := make([]providers.AccountUsage, 0, len(sources))
	for _, source := range sources {
		report := source.observer.AccountUsage()
		report.Provider = source.snapshot.Provider
		report.AgentID = source.snapshot.ID
		report.SourceLabel = stringPointer(source.snapshot.ID)
		result = append(result, report)
	}
	if len(result) == 0 {
		result = append(result, providers.AccountUsage{Provider: "codex", DisplayName: "Codex", Status: "unavailable", Windows: []providers.AccountUsageWindow{}})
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
