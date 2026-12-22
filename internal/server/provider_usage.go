package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/store"
)

type accountUsageState struct {
	scope      string
	id         string
	generation uint64
	reports    []providers.AccountUsage
}

func accountUsageError(provider string, err error, previous providers.AccountUsage) providers.AccountUsage {
	message := err.Error()
	result := providers.AccountUsage{Provider: provider, DisplayName: usageDisplayName(provider), Status: "error", Windows: []providers.AccountUsageWindow{}, Error: &message}
	if previous.LastSuccessful != nil {
		previous = *previous.LastSuccessful
	}
	if previous.Status == "available" {
		previous.LastSuccessful = nil
		result.LastSuccessful = &previous
	}
	return result
}

func retainAccountUsageHistory(reports, previous []providers.AccountUsage) {
	goodByAccount := make(map[string]*providers.AccountUsage)
	for _, report := range previous {
		if report.LastSuccessful != nil {
			report = *report.LastSuccessful
		}
		if report.AccountID == "" || report.Status != "available" {
			continue
		}
		report.LastSuccessful = nil
		goodByAccount[report.AccountID] = &report
	}
	for i := range reports {
		if reports[i].Status != "available" && reports[i].LastSuccessful == nil {
			reports[i].LastSuccessful = goodByAccount[reports[i].AccountID]
		}
	}
}

func (s *Server) listProviderAccountUsage(ctx context.Context) []providers.AccountUsage {
	return s.providerAccountUsage(ctx, "", false)
}

// usageLaunchConfig keeps only provider-entry fields that can change the quota
// launch or its account identity. Display metadata and fixture/UI flags must not
// invalidate a cached or in-flight last-known report.
func usageLaunchConfig(cfg map[string]any) map[string]any {
	selected := make(map[string]any)
	for _, key := range []string{"extends", "command", "env", "extraArgs", "options", "params"} {
		if value, ok := cfg[key]; ok {
			selected[key] = value
		}
	}
	return selected
}

func usageScope(cfg providers.LaunchConfig) (string, error) {
	spec, command, argv, err := providers.ProviderCommandForLaunch(cfg)
	if err != nil {
		return "", err
	}
	lookup := command
	if !filepath.IsAbs(lookup) && strings.ContainsAny(lookup, `/\`) {
		lookup = filepath.Join(cfg.Cwd, lookup)
	}
	resolved := execres.LookupEnv(lookup, cfg.Env)
	binaryIdentity := providerBinaryFileIdentity(resolved)
	if !strings.ContainsAny(command, `/\`) {
		binaryIdentity = providerBinaryIdentityEnv(command, cfg.Env)
	}
	launcherFiles := execres.LaunchFileIdentities(resolved, cfg.Cwd, argv[min(1, len(argv)):])
	env := make(map[string]string)
	for _, entry := range cfg.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		env[key] = value
	}
	// Resolution is metadata-only: listing quota must not run version probes.
	// Include the effective last-value environment and cwd at every check, so a
	// changed inherited launch cannot reuse a previous account's report.
	encoded, _ := json.Marshal([]any{cfg.Provider, spec.ID, spec.Protocol, providers.AccountUsageFamily(cfg.Provider, cfg.ProviderConfig), cfg.ProviderConfig["extends"], usageLaunchConfig(cfg.ProviderConfig), command, resolved, binaryIdentity, launcherFiles, argv, cfg.Cwd, env})
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func (s *Server) providerAccountUsage(ctx context.Context, sourceID string, refresh bool) []providers.AccountUsage {
	config := s.store.LoadDaemonConfig()
	configured, _ := config["providers"].(map[string]any)
	result := make([]providers.AccountUsage, 0, len(providers.UsageSources))
	sources := usageIntegrationSources(providers.UsageSourcesForConfig(configured), config["usageIntegrations"])
	s.pruneExternalUsage(sources)
	for _, source := range sources {
		if sourceID != "" && source.ID != sourceID && source.ProviderID != sourceID {
			continue
		}
		reports := s.usageSourceReports(ctx, source, configured, refresh)
		for _, report := range reports {
			report.SourceID, report.HostID, report.Refresh = source.ID, s.serverID, source.Refresh
			report.DisplayName = source.Label
			if report.AccountID == "" {
				report.AccountID = report.AgentID
			}
			report.ID = source.ID + ":" + report.AccountID
			result = append(result, report)
		}
	}
	return result
}

func (s *Server) usageSourceReports(ctx context.Context, source providers.UsageSource, configured map[string]any, refresh bool) []providers.AccountUsage {
	empty := providers.AccountUsage{Provider: source.ID, DisplayName: source.Label, Windows: []providers.AccountUsageWindow{}}
	if source.Integration != nil || source.ConfigurationError != "" || source.ID == "openrouter-host" || source.ID == "minimax" {
		return s.externalUsageReport(ctx, source, refresh)
	}
	if source.Refresh == "unsupported" {
		empty.Status = "unsupported"
		if reason := externalUsageLimitation(source.ID); reason != "" {
			empty.Error = &reason
		}
		return []providers.AccountUsage{empty}
	}
	if source.Refresh == "observed" {
		return s.observedProviderAccountUsage(source, configured)
	}
	cfg, _ := configured[source.ProviderID].(map[string]any)
	if cfg == nil || cfg["enabled"] == false {
		s.accountUsageMu.Lock()
		delete(s.accountUsageReports, source.ID)
		s.accountUsageMu.Unlock()
		empty.Status = "missing"
		return []providers.AccountUsage{empty}
	}
	launch := providers.LaunchConfig{Provider: source.ProviderID, ProviderConfig: cfg, Cwd: s.homeDir, Env: s.agentEnv(store.AgentRecord{Provider: source.ProviderID})}
	scope, err := usageScope(launch)
	if err != nil {
		s.accountUsageMu.Lock()
		delete(s.accountUsageReports, source.ID)
		s.accountUsageMu.Unlock()
		return []providers.AccountUsage{accountUsageError(source.ID, err, providers.AccountUsage{})}
	}
	s.accountUsageMu.Lock()
	state := s.accountUsageReports[source.ID]
	if state == nil || state.scope != scope {
		state = &accountUsageState{scope: scope, id: rand.Text()}
		s.accountUsageReports[source.ID] = state
	}
	previous := append([]providers.AccountUsage(nil), state.reports...)
	if refresh {
		state.generation++
	}
	generation := state.generation
	s.accountUsageMu.Unlock()
	if !refresh {
		if len(previous) > 0 {
			return previous
		}
		empty.Status = "not_fetched"
		return []providers.AccountUsage{empty}
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	reports, err := s.fetchAccountUsageReports(fetchCtx, launch)
	cancel()
	if err != nil {
		reports = make([]providers.AccountUsage, 0, max(1, len(previous)))
		if len(previous) == 0 {
			previous = []providers.AccountUsage{{}}
		}
		for _, good := range previous {
			report := accountUsageError(source.ID, err, good)
			report.AccountID, report.AccountLabel = good.AccountID, good.AccountLabel
			reports = append(reports, report)
		}
	}
	retainAccountUsageHistory(reports, previous)
	for i := range reports {
		if reports[i].FetchedAt == nil {
			reports[i].FetchedAt = stringPointer(time.Now().UTC().Format(time.RFC3339Nano))
		}
		if reports[i].AccountID == "" {
			// No native identity: retain an opaque host-local ID only for this launch.
			reports[i].AccountID = fmt.Sprintf("%s:%d", state.id, i)
		}
	}
	// A config edit or a newer refresh invalidates both the cache write and this
	// response. Read current cached data instead; never run another native command.
	currentConfig := s.store.LoadDaemonConfig()
	currentProviders, _ := currentConfig["providers"].(map[string]any)
	currentCfg, _ := currentProviders[source.ProviderID].(map[string]any)
	currentScope, scopeErr := usageScope(providers.LaunchConfig{Provider: source.ProviderID, ProviderConfig: currentCfg, Cwd: s.homeDir, Env: s.agentEnv(store.AgentRecord{Provider: source.ProviderID})})
	if currentCfg == nil || currentCfg["enabled"] == false || scopeErr != nil || currentScope != scope {
		return s.providerAccountUsage(ctx, source.ID, false)
	}
	s.accountUsageMu.Lock()
	if s.accountUsageReports[source.ID] != state || state.generation != generation {
		s.accountUsageMu.Unlock()
		return s.providerAccountUsage(ctx, source.ID, false)
	}
	state.reports = reports
	s.accountUsageMu.Unlock()
	return reports
}

func (s *Server) fetchNativeAccountUsageReports(ctx context.Context, launch providers.LaunchConfig) ([]providers.AccountUsage, error) {
	if providers.AccountUsageFamily(launch.Provider, launch.ProviderConfig) == "muse" {
		return s.attachedMuseAccountUsage(ctx, launch)
	}
	return providers.FetchAccountUsageReports(ctx, launch)
}

// attachedMuseAccountUsage only consults already attached runtimes. Each runtime keeps
// its own opaque identity because MSP publishes no stable account identifier.
func (s *Server) attachedMuseAccountUsage(ctx context.Context, launch providers.LaunchConfig) ([]providers.AccountUsage, error) {
	type source struct {
		snapshot store.AgentRecord
		reader   providers.AttachedAccountUsageReader
		session  providers.ManagedSession
	}
	s.mu.Lock()
	var sources []source
	for _, agent := range s.agents {
		snapshot := agent.recordSnapshot()
		if snapshot.Provider != launch.Provider {
			continue
		}
		if reader, ok := agent.session.(providers.AttachedAccountUsageReader); ok {
			sources = append(sources, source{snapshot, reader, agent.session})
		}
	}
	s.mu.Unlock()
	sort.Slice(sources, func(i, j int) bool { return sources[i].snapshot.ID < sources[j].snapshot.ID })
	var reports []providers.AccountUsage
	for _, source := range sources {
		candidate := launch
		candidate.Cwd = source.snapshot.Cwd
		// The selected source's environment is authoritative. A per-agent override
		// must not turn a host refresh into a read of another account.
		report, matched, err := source.reader.ReadAccountUsage(ctx, candidate)
		s.mu.Lock()
		current := s.agents[source.snapshot.ID]
		stillAttached := current != nil && current.session == source.session
		s.mu.Unlock()
		if !matched || !stillAttached {
			continue
		}
		if err != nil {
			failed := accountUsageError(launch.Provider, err, providers.AccountUsage{})
			failed.AccountID = report.AccountID
			report = failed
		}
		report.AgentID = source.snapshot.ID
		report.SourceLabel = stringPointer(source.snapshot.ID)
		reports = append(reports, report)
	}
	if len(reports) == 0 {
		return []providers.AccountUsage{{Provider: launch.Provider, Status: "unavailable", Windows: []providers.AccountUsageWindow{}, Error: stringPointer("Muse quota requires an attached session matching this provider's command and environment.")}}, nil
	}
	return reports, nil
}

// observedProviderAccountUsage never launches or polls a provider. Each process is a distinct
// observation source, even when its plan and quota happen to match another process.
func (s *Server) observedProviderAccountUsage(usageSource providers.UsageSource, configured map[string]any) []providers.AccountUsage {
	cfg, _ := configured[usageSource.ProviderID].(map[string]any)
	family := providers.AccountUsageFamily(usageSource.ProviderID, cfg)
	type source struct {
		snapshot store.AgentRecord
		observer providers.AccountUsageObserver
	}
	s.mu.Lock()
	var sources []source
	for _, agent := range s.agents {
		if agent.recordSnapshot().Provider != usageSource.ProviderID {
			continue
		}
		if observer, ok := agent.session.(providers.AccountUsageObserver); ok {
			sources = append(sources, source{agent.recordSnapshot(), observer})
		}
	}
	s.mu.Unlock()
	sort.Slice(sources, func(i, j int) bool { return sources[i].snapshot.ID < sources[j].snapshot.ID })
	result := make([]providers.AccountUsage, 0, len(sources))
	for _, source := range sources {
		report := source.observer.AccountUsage()
		if report.Provider != family {
			continue
		}
		report.Provider = source.snapshot.Provider
		report.AgentID = source.snapshot.ID
		report.SourceLabel = stringPointer(source.snapshot.ID)
		result = append(result, report)
	}
	if len(result) == 0 {
		result = append(result, providers.AccountUsage{Provider: usageSource.ProviderID, DisplayName: usageSource.Label, Status: "missing", Windows: []providers.AccountUsageWindow{}})
	}
	return result
}

func usageDisplayName(id string) string {
	for _, source := range providers.UsageSources {
		if source.ID == strings.TrimSpace(id) {
			return source.Label
		}
	}
	return id
}

func stringPointer(value string) *string { return &value }
