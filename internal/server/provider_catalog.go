package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// providerCatalog is the provider snapshot the daemon serves from memory.
//
// It exists because building one is slow: every built-in provider's CLI is executed to decide
// whether it is available, and a cold pi probe spawns the CLI. Node keeps the same state in its
// snapshot manager and answers reads from it.
type providerCatalog struct {
	entries          []map[string]any
	hash             string
	fetchedAt        map[string]string
	generatedAt      string
	compact          map[string]any
	gooseFingerprint string
}

// providerCatalogKey normalizes the scope a catalog belongs to.
//
// An empty scope is the host-wide catalog. Anything else is a workspace: Node keys its snapshot
// manager the same way, because the same provider can expose different models (and a different
// availability answer) in different checkouts.
func providerCatalogKey(cwd string) string {
	trimmed := strings.TrimSpace(cwd)
	if trimmed == "" {
		return ""
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return filepath.Clean(trimmed)
	}
	return absolute
}

// buildCatalog assembles a catalog from the runtime metadata the caller already has.
//
// A nil discover func means "spec metadata only": runtime discovery probes do not run,
// which is what a request can afford while the probing build is still in flight.
func (s *Server) buildCatalog(cfg map[string]any, discover func(providerID string) providers.ProviderCatalog) *providerCatalog {
	var catalog *providerCatalog
	if discover == nil {
		catalog = catalogFromEntries(providers.BuildSnapshotMetadata(s.piCommand, providersFromConfig(cfg)))
	} else {
		catalog = catalogFromEntries(providers.BuildSnapshotEntries(discover, s.piCommand, providersFromConfig(cfg)))
	}
	catalog.gooseFingerprint = gooseCatalogFingerprint(providersFromConfig(cfg))
	return catalog
}

func catalogFromEntries(entries []map[string]any) *providerCatalog {
	for _, entry := range entries {
		if entry["error"] != nil {
			delete(entry, "fetchedAt")
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return &providerCatalog{
		entries:     entries,
		hash:        providerSnapshotHash(entries),
		fetchedAt:   providerFetchedAt(entries, now),
		generatedAt: now,
		compact:     providers.BuildCompactSnapshot(entries),
	}
}

// buildProviderCatalog probes and assembles a fresh catalog for one scope.
//
// This is the expensive path; it runs in the background, never in a request handler.
func (s *Server) buildProviderCatalog(ctx context.Context, cfg map[string]any, cwd string) *providerCatalog {
	return s.buildProviderCatalogFor(ctx, cfg, cwd, nil)
}

// buildProviderCatalogFor discovers only the requested providers. nil/empty means a full build.
func (s *Server) buildProviderCatalogFor(ctx context.Context, cfg map[string]any, cwd string, only []string) *providerCatalog {
	wanted := make(map[string]bool, len(only))
	for _, id := range only {
		wanted[id] = true
	}
	selective := len(wanted) > 0
	piConfig, _ := providersFromConfig(cfg)["pi"].(map[string]any)
	piSpec := providers.ResolveProviderSpecWithConfig("pi", piConfig)
	nativePi := piSpec.Protocol == "pi-rpc"
	var piModels []pi.CatalogModel
	if nativePi && piConfig["enabled"] != false && (!selective || wanted["pi"]) {
		piModels = s.probePiModelsInCwd(ctx, cwd)
	}
	discover := func(providerID string) providers.ProviderCatalog {
		// Pi was just probed (its catalog drives the naming model too); do not spawn it twice.
		if providerID == "pi" && nativePi {
			return providers.ProviderCatalog{Models: piModels}
		}
		return s.discoveredProviderCatalog(ctx, providerID, cwd)
	}
	return catalogFromEntries(providers.BuildSnapshotEntriesFor(discover, s.piCommand, providersFromConfig(cfg), only))
}

func (s *Server) discoveredProviderCatalog(ctx context.Context, providerID, cwd string) providers.ProviderCatalog {
	config := s.providerConfigFor(providerID)
	spec, _, err := providers.ProviderSpecForLaunch(providerID, config)
	if err != nil {
		return providers.ProviderCatalog{Error: err.Error()}
	}
	switch spec.Protocol {
	case "omp-rpc":
		return providers.ProbeOMPCatalog(ctx, providers.LaunchConfig{Provider: providerID, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: providerID}), ProviderConfig: config})
	case "msp":
		return providers.ProbeMuseCatalog(ctx, providers.LaunchConfig{Provider: providerID, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: providerID}), ProviderConfig: config})
	case "pi-rpc":
		models := s.probePiLaunch(ctx, providers.LaunchConfig{Provider: providerID, ProviderConfig: config, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: providerID})})
		return providers.ProviderCatalog{Models: models}
	case "codex-rpc":
		return providers.ProviderCatalog{Models: s.discoveredModels(ctx, providerID, cwd)}
	case "claude-stream":
		return s.discoveredClaudeModels(ctx, providerID)
	case "opencode-http":
		return s.probeOpenCodeCatalogFor(ctx, providerID, config, cwd)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	catalog, err := providers.FetchACPProviderCatalog(probeCtx, providerID, config, cwd)
	if err != nil {
		return providers.ProviderCatalog{Error: err.Error()}
	}
	return catalog
}

func (s *Server) discoveredClaudeModels(ctx context.Context, providerID string) providers.ProviderCatalog {
	config := s.providerConfigFor(providerID)
	_, command, argv, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: providerID, ProviderConfig: config})
	if err != nil {
		return providers.ProviderCatalog{Error: err.Error()}
	}
	launchConfig := make(map[string]any, len(config)+1)
	for key, value := range config {
		launchConfig[key] = value
	}
	launchConfig["command"] = append([]string{command}, argv[min(1, len(argv)):]...)
	version := providers.ProbeClaudeCodeVersion(ctx, launchConfig)
	discovered, err := providers.ProbeClaudeModels(ctx, launchConfig)
	catalog := providers.ProviderCatalog{
		Models:         providers.ClaudeModelsWithSettingsVersion(config, version, discovered),
		ModelsProvided: true,
	}
	if err != nil {
		catalog.Error = err.Error()
		catalog.Models = providers.ClaudeModelsWithSettingsVersion(config, version, map[string]struct{}{})
	}
	return catalog
}

func (s *Server) probeOpenCodeCatalog(ctx context.Context, cwd string) providers.ProviderCatalog {
	return s.probeOpenCodeCatalogFor(ctx, "opencode", s.providerConfigFor("opencode"), cwd)
}

func (s *Server) probeOpenCodeCatalogFor(ctx context.Context, providerID string, config map[string]any, cwd string) providers.ProviderCatalog {
	_, command, argv, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: providerID, ProviderConfig: config, Env: s.agentEnv(store.AgentRecord{Provider: providerID})})
	if err != nil {
		return providers.ProviderCatalog{Error: err.Error()}
	}
	return providers.ProbeOpenCodeCatalog(ctx, s.homeDir, command, argv[min(1, len(argv)):], cwd, s.agentEnv(store.AgentRecord{Provider: providerID}))
}

// Only providers whose catalog depends on the user's own config live here. The result is empty when
// the probe fails or the provider has no runtime discovery, and the caller keeps the spec catalog.
func (s *Server) discoveredModels(ctx context.Context, providerID, cwd string) []sdk.CatalogModel {
	config := s.providerConfigFor(providerID)
	launch := providers.LaunchConfig{Provider: providerID, ProviderConfig: config, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: providerID})}
	spec := providers.ResolveProviderSpecWithConfig(providerID, config)
	switch spec.Protocol {
	case "pi-rpc":
		if providerID == "pi" {
			launch.CommandOverride = s.piCommand
		}
		return s.probePiLaunch(ctx, launch)
	case "codex-rpc":
		_, command, argv, err := providers.ResolveProviderLaunch(launch)
		if err != nil {
			return nil
		}
		models, err := providers.ProbeCodexModels(ctx, command, cwd, launch.Env, argv[min(1, len(argv)):]...)
		if err != nil {
			return nil
		}
		return models
	case "opencode-http":
		return s.probeOpenCodeCatalogFor(ctx, providerID, config, cwd).Models
	}
	return nil
}

// providerConfigFor returns the effective launch entry for one provider, or nil.
//
// The saved entry and its configured base decide `extends` and the launch argv. A custom
// provider exists only here — `GetProviderSpec` cannot know its configured launch settings.
func (s *Server) providerConfigFor(providerID string) map[string]any {
	providersCfg := providersFromConfig(s.store.LoadDaemonConfig())
	if providersCfg == nil {
		return nil
	}
	entry, _ := providersCfg[providerID].(map[string]any)
	return entry
}

func (s *Server) resolveAgentModel(rec store.AgentRecord, model string) (string, string, error) {
	config := s.providerConfigFor(rec.Provider)
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, config)
	options, err := providers.EffectiveProviderOptions(rec.Provider, config, providerOptionsOf(rec))
	if err != nil {
		return "", "", err
	}
	return spec.ResolveModelIdentity(model, options)
}

func (s *Server) cachedProviderCatalog(cwd string) *providerCatalog {
	s.loadProviderCatalogCache()
	s.invalidateChangedGooseCatalogs()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	return s.providerCatalogs[providerCatalogKey(cwd)]
}

// providerModelsFromCatalog returns the newest cached model metadata for a provider.
func (s *Server) providerModelsFromCatalog(providerID, cwd string) []sdk.CatalogModel {
	s.invalidateChangedGooseCatalogs()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	var selected []sdk.CatalogModel
	var latest string
	preferredKey := ""
	if cwd != "" {
		preferredKey = providerCatalogKey(cwd)
		if s.providerCatalogs[preferredKey] == nil {
			preferredKey = ""
		}
	}
	for key, catalog := range s.providerCatalogs {
		if cwd != "" && key != preferredKey {
			continue
		}
		if catalog.generatedAt < latest {
			continue
		}
		for _, entry := range catalog.entries {
			if entry["provider"] != providerID {
				continue
			}
			encoded, err := json.Marshal(entry["models"])
			if err != nil {
				continue
			}
			var models []sdk.CatalogModel
			if json.Unmarshal(encoded, &models) == nil {
				selected, latest = models, catalog.generatedAt
			}
		}
	}
	return selected
}

func (s *Server) providerModesFromCatalog(providerID, cwd string) []providers.ModeDefinition {
	s.invalidateChangedGooseCatalogs()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	var selected []providers.ModeDefinition
	var latest string
	preferredKey := ""
	if cwd != "" {
		preferredKey = providerCatalogKey(cwd)
		if s.providerCatalogs[preferredKey] == nil {
			preferredKey = ""
		}
	}
	for key, catalog := range s.providerCatalogs {
		if cwd != "" && key != preferredKey {
			continue
		}
		if catalog.generatedAt < latest {
			continue
		}
		for _, entry := range catalog.entries {
			if entry["provider"] != providerID {
				continue
			}
			encoded, err := json.Marshal(entry["modes"])
			if err != nil {
				continue
			}
			var modes []providers.ModeDefinition
			if json.Unmarshal(encoded, &modes) == nil && len(modes) > 0 {
				selected, latest = modes, catalog.generatedAt
			}
		}
	}
	return selected
}

// storeProviderCatalog caches a catalog for one scope. A nil catalog drops the scope, which is how
// a refresh asks for a fresh probe instead of the cached answer.
func (s *Server) storeProviderCatalog(cwd string, catalog *providerCatalog) {
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if catalog == nil {
		delete(s.providerCatalogs, key)
		delete(s.providerCatalogDiscovered, key)
		return
	}
	s.providerCatalogs[key] = catalog
}

// rebuildProviderCatalogFor joins overlapping provider work without blocking unrelated providers.
// A full startup build retains a scope-wide reservation until its catalog is available.
func (s *Server) rebuildProviderCatalogFor(ctx context.Context, cfg map[string]any, cwd string, only []string) (*providerCatalog, bool) {
	return s.rebuildProviderCatalog(ctx, cfg, cwd, only, false)
}

func (s *Server) rebuildProviderCatalog(ctx context.Context, cfg map[string]any, cwd string, only []string, background bool) (*providerCatalog, bool) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.backgroundContext(), cancel)
	defer stop()
	defer cancel()
	if len(only) > 0 {
		return s.rebuildTargetedProviderCatalog(ctx, cfg, cwd, only, background)
	}
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	if s.providerCatalogInvalidated == nil {
		s.providerCatalogInvalidated = make(chan struct{})
	}
	invalidated := s.providerCatalogInvalidated
	s.providerCatalogMu.Unlock()
	for {
		s.providerCatalogMu.Lock()
		if s.providerCatalogCacheClosed || ctx.Err() != nil || invalidated != s.providerCatalogInvalidated {
			cached := s.providerCatalogs[key]
			s.providerCatalogMu.Unlock()
			return cached, false
		}
		if s.providerCatalogRefreshing == nil {
			s.providerCatalogRefreshing = make(map[string]chan struct{})
		}
		wait := s.providerCatalogRefreshing[key]
		if wait == nil {
			for _, pending := range s.providerCatalogProviderRefreshing[key] {
				wait = pending
				break
			}
		}
		if wait != nil {
			waitStarted := s.providerCatalogWaitStarted
			s.providerCatalogMu.Unlock()
			if waitStarted != nil {
				waitStarted()
			}
			select {
			case <-ctx.Done():
				return s.cachedProviderCatalog(cwd), false
			case <-invalidated:
				return s.cachedProviderCatalog(cwd), false
			case <-wait:
				continue
			}
		}
		wait = make(chan struct{})
		s.providerCatalogRefreshing[key] = wait
		s.providerCatalogBuildWg.Add(1)
		s.providerCatalogSeq++
		ticket := s.providerCatalogSeq
		s.providerCatalogMu.Unlock()

		defer s.providerCatalogBuildWg.Done()
		defer func() {
			s.providerCatalogMu.Lock()
			if s.providerCatalogRefreshing[key] == wait {
				delete(s.providerCatalogRefreshing, key)
			}
			close(wait)
			s.providerCatalogMu.Unlock()
		}()
		return s.buildAndCommitProviderCatalogTicket(ctx, cfg, cwd, only, ticket, background)
	}
}

func (s *Server) rebuildTargetedProviderCatalog(ctx context.Context, cfg map[string]any, cwd string, only []string, background bool) (*providerCatalog, bool) {
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	if s.providerCatalogInvalidated == nil {
		s.providerCatalogInvalidated = make(chan struct{})
	}
	invalidated := s.providerCatalogInvalidated
	s.providerCatalogMu.Unlock()
	committed := false
	for _, id := range only {
		for {
			s.providerCatalogMu.Lock()
			if s.providerCatalogCacheClosed || ctx.Err() != nil || invalidated != s.providerCatalogInvalidated {
				s.providerCatalogMu.Unlock()
				return s.cachedProviderCatalog(cwd), false
			}
			wait := s.providerCatalogRefreshing[key]
			fullBuild := wait != nil
			if !fullBuild {
				wait = s.providerCatalogProviderRefreshing[key][id]
			}
			if wait != nil {
				waitStarted := s.providerCatalogWaitStarted
				s.providerCatalogMu.Unlock()
				if waitStarted != nil {
					waitStarted()
				}
				select {
				case <-ctx.Done():
					return s.cachedProviderCatalog(cwd), false
				case <-invalidated:
					return s.cachedProviderCatalog(cwd), false
				case <-wait:
				}
				if fullBuild {
					continue
				}
				break
			}
			if s.providerCatalogProviderRefreshing == nil {
				s.providerCatalogProviderRefreshing = make(map[string]map[string]chan struct{})
			}
			if s.providerCatalogProviderRefreshing[key] == nil {
				s.providerCatalogProviderRefreshing[key] = make(map[string]chan struct{})
			}
			wait = make(chan struct{})
			s.providerCatalogProviderRefreshing[key][id] = wait
			s.providerCatalogBuildWg.Add(1)
			s.providerCatalogSeq++
			ticket := s.providerCatalogSeq
			s.providerCatalogMu.Unlock()
			_, current := s.buildAndCommitProviderCatalogTicket(ctx, cfg, cwd, []string{id}, ticket, background)
			committed = committed || current
			s.providerCatalogMu.Lock()
			if s.providerCatalogProviderRefreshing[key][id] == wait {
				delete(s.providerCatalogProviderRefreshing[key], id)
			}
			close(wait)
			s.providerCatalogMu.Unlock()
			s.providerCatalogBuildWg.Done()
			break
		}
	}
	return s.cachedProviderCatalog(cwd), committed
}

func (s *Server) buildAndCommitProviderCatalogTicket(ctx context.Context, cfg map[string]any, cwd string, only []string, ticket uint64, background bool) (*providerCatalog, bool) {
	s.providerCatalogMu.Lock()
	stopped := ctx.Err() != nil || s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor
	s.providerCatalogMu.Unlock()
	if stopped {
		return s.cachedProviderCatalog(cwd), false
	}
	build := s.buildProviderCatalogFor
	if s.providerCatalogBuilder != nil {
		build = s.providerCatalogBuilder
	}
	gooseFingerprint := gooseCatalogFingerprint(providersFromConfig(cfg))
	catalog := build(ctx, cfg, cwd, only)
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if ctx.Err() != nil || s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor {
		return s.providerCatalogs[key], false
	}
	prior := s.providerCatalogs[key]
	if len(only) > 0 {
		if prior == nil {
			prior = s.buildCatalog(cfg, nil)
		}
		if background {
			catalog = preserveBackgroundProviderCatalog(prior, catalog)
		}
		catalog = mergeProviderCatalogEntries(prior, catalog, only)
	} else if prior != nil {
		catalog = preserveFailedProviderCatalogEntries(prior, catalog)
	}
	catalog.gooseFingerprint = gooseFingerprint
	return catalog, s.commitProviderCatalogLocked(key, ticket, catalog, len(only) > 0)
}

// Background refreshes must not replace a usable catalog with a transient failure.
func preserveBackgroundProviderCatalog(prior, refreshed *providerCatalog) *providerCatalog {
	previous := make(map[string]map[string]any, len(prior.entries))
	for _, entry := range prior.entries {
		id, _ := entry["provider"].(string)
		previous[id] = entry
	}
	for i, entry := range refreshed.entries {
		id, _ := entry["provider"].(string)
		old := previous[id]
		if old["status"] == "ready" && (entry["status"] != "ready" || entry["incomplete"] == true) {
			refreshed.entries[i] = old
		}
	}
	return refreshed
}

func preserveFailedProviderCatalogEntries(prior, refreshed *providerCatalog) *providerCatalog {
	previous := make(map[string]map[string]any, len(prior.entries))
	for _, entry := range prior.entries {
		id, _ := entry["provider"].(string)
		previous[id] = entry
	}
	entries := make([]map[string]any, 0, len(refreshed.entries))
	for _, entry := range refreshed.entries {
		id, _ := entry["provider"].(string)
		old := previous[id]
		if entry["error"] != nil && old != nil {
			for _, field := range []string{"models", "modes", "shownModels", "fetchedAt"} {
				if old[field] != nil {
					entry[field] = old[field]
				}
			}
		}
		entries = append(entries, entry)
	}
	now := refreshed.generatedAt
	return &providerCatalog{entries: entries, hash: providerSnapshotHash(entries), fetchedAt: providerFetchedAt(entries, now), generatedAt: now, compact: providers.BuildCompactSnapshot(entries)}
}

func mergeProviderCatalogEntries(prior, refreshed *providerCatalog, only []string) *providerCatalog {
	wanted := make(map[string]bool, len(only))
	for _, id := range only {
		wanted[id] = true
	}
	updated := make(map[string]map[string]any, len(refreshed.entries))
	for _, entry := range refreshed.entries {
		if id, _ := entry["provider"].(string); wanted[id] {
			updated[id] = entry
		}
	}
	entries := make([]map[string]any, 0, len(prior.entries))
	for _, old := range prior.entries {
		id, _ := old["provider"].(string)
		next := updated[id]
		if !wanted[id] {
			entries = append(entries, old)
			continue
		}
		if next == nil {
			entries = append(entries, old)
			continue
		}
		if next["error"] != nil {
			delete(next, "fetchedAt")
			for _, field := range []string{"models", "modes", "shownModels"} {
				if old[field] != nil {
					next[field] = old[field]
				}
			}
			if ts, ok := old["fetchedAt"]; ok {
				next["fetchedAt"] = ts
			}
		}
		entries = append(entries, next)
		delete(updated, id)
	}
	for _, next := range refreshed.entries {
		id, _ := next["provider"].(string)
		if updated[id] != nil {
			entries = append(entries, next)
			delete(updated, id)
		}
	}
	now := refreshed.generatedAt
	return &providerCatalog{entries: entries, hash: providerSnapshotHash(entries), fetchedAt: providerFetchedAt(entries, now), generatedAt: now, compact: providers.BuildCompactSnapshot(entries)}
}

func (s *Server) beginProviderCatalogBuild() uint64 {
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	s.providerCatalogSeq++
	return s.providerCatalogSeq
}

// commitProviderCatalog caches the catalog a build produced if the build is still the newest for
// its scope and started after the last providers edit.
func (s *Server) commitProviderCatalog(cwd string, ticket uint64, catalog *providerCatalog) bool {
	fingerprint := gooseCatalogFingerprint(providersFromConfig(s.store.LoadDaemonConfig()))
	if catalog.gooseFingerprint != "" && catalog.gooseFingerprint != fingerprint {
		return false
	}
	catalog.gooseFingerprint = fingerprint
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	return s.commitProviderCatalogLocked(key, ticket, catalog, false)
}

// Targeted commits merge under the same lock; a newer unrelated result is not a reason to drop one.
func (s *Server) commitProviderCatalogLocked(key string, ticket uint64, catalog *providerCatalog, targeted bool) bool {
	if s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor || (!targeted && ticket <= s.providerCatalogPublished[key]) {
		return false
	}
	if s.providerCatalogPublished == nil {
		s.providerCatalogPublished = make(map[string]uint64)
	}
	if ticket > s.providerCatalogPublished[key] {
		s.providerCatalogPublished[key] = ticket
	}
	s.providerCatalogs[key] = catalog
	if s.providerCatalogDiscovered == nil {
		s.providerCatalogDiscovered = make(map[string]bool)
	}
	s.providerCatalogDiscovered[key] = true
	s.providerCatalogCacheLoaded = true
	s.persistProviderCatalogCacheLocked()
	return true
}

// invalidateProviderCatalogs drops every scope, and makes every build already running stale.
//
// A providers-config edit is global: the same entry decides availability, models and modes in the
// host catalog and in every workspace-scoped one. Rebuilding only the host scope left the
// workspace catalogs serving the provider exactly as it was before the edit, so a client that had
// already read the scoped catalog kept seeing a provider the user had just disabled.
func (s *Server) invalidateProviderCatalogs() {
	s.invalidateProviderAvailability(nil)
	s.providerCatalogPublishMu.Lock()
	defer s.providerCatalogPublishMu.Unlock()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if s.providerCatalogCacheClosed {
		return
	}
	s.providerCatalogs = make(map[string]*providerCatalog)
	s.providerCatalogDiscovered = make(map[string]bool)
	s.providerCatalogFloor = s.providerCatalogSeq
	if s.providerCatalogInvalidated != nil {
		close(s.providerCatalogInvalidated)
	}
	s.providerCatalogInvalidated = make(chan struct{})
	s.providerCatalogRefreshing = make(map[string]chan struct{})
	s.providerCatalogProviderRefreshing = make(map[string]map[string]chan struct{})
	s.providerCatalogCacheLoaded = true
	s.clearProviderCatalogCache()
}

// providerCatalogOrBuild returns the cached catalog, or the spec-only one while the probing build
// runs in the background.
//
// The read must never wait for a probe. Building runs every provider CLI to discover its models —
// `opencode models` alone can take seconds, and a stuck one runs to its timeout — so serving the
// first request synchronously left the app rendering an empty provider list; the model picker then
// opened before any provider existed and stayed on the provider step.
func (s *Server) providerCatalogOrBuild(cwd string) *providerCatalog {
	if catalog := s.cachedProviderCatalog(cwd); catalog != nil {
		return catalog
	}
	// A workspace without its own catalog reads the host one without waiting for a probe. Build its
	// own snapshot in the background because provider discovery can differ between checkouts.
	if cwd != "" {
		if catalog := s.cachedProviderCatalog(""); catalog != nil {
			s.startProviderCatalogBuild(cwd)
			return catalog
		}
	}
	catalog, stored := s.cacheStaticProviderCatalog(cwd)
	if stored {
		s.startProviderCatalogBuild(cwd)
	}
	return catalog
}

// cacheStaticProviderCatalog stores the spec-only catalog unless a probing build got there first.
//
// Storing it is what keeps a burst of cold requests from each running the availability probes, and
// what lets `providerCatalogOrBuild` tell "no catalog yet" from "cache is warm". It reports whether
// this call stored the catalog, which is also when a background build has to start.
func (s *Server) cacheStaticProviderCatalog(cwd string) (*providerCatalog, bool) {
	catalog := s.buildCatalog(s.store.LoadDaemonConfig(), nil)
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if s.providerCatalogs == nil {
		s.providerCatalogs = make(map[string]*providerCatalog)
	}
	if cached := s.providerCatalogs[key]; cached != nil {
		return cached, false
	}
	s.providerCatalogs[key] = catalog
	return catalog, true
}

// startProviderCatalogBuild probes one scope in the background and broadcasts the catalog when it
// lands. One build per scope at a time: the clients that ask meanwhile read the static catalog.
//
// It reports whether a build started. A daemon that is shutting down starts none: the probes
// would outlive it. Close cancels and waits for an in-flight build before shutting down provider
// pools, so any OpenCode server created by discovery remains owned until its process tree is stopped.
func (s *Server) startProviderCatalogBuild(cwd string) bool {
	ctx := s.backgroundContext()
	if ctx.Err() != nil {
		return false
	}
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed || s.providerCatalogRefreshing[key] != nil || len(s.providerCatalogProviderRefreshing[key]) > 0 {
		s.providerCatalogMu.Unlock()
		return false
	}
	if s.providerCatalogRefreshing == nil {
		s.providerCatalogRefreshing = make(map[string]chan struct{})
	}
	wait := make(chan struct{})
	s.providerCatalogRefreshing[key] = wait
	s.providerCatalogBuildWg.Add(1)
	s.providerCatalogSeq++
	ticket := s.providerCatalogSeq
	s.providerCatalogMu.Unlock()

	go func() {
		retry := false
		defer s.providerCatalogBuildWg.Done()
		defer func() {
			s.providerCatalogMu.Lock()
			if s.providerCatalogRefreshing[key] == wait {
				delete(s.providerCatalogRefreshing, key)
			}
			close(wait)
			s.providerCatalogMu.Unlock()
			if retry {
				s.startProviderCatalogBuild(cwd)
			}
		}()
		probeTimeout := s.providerCatalogProbeTimeout
		if probeTimeout == 0 {
			probeTimeout = 30 * time.Second
		}
		if ctx.Err() != nil {
			return
		}
		probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		cfg := s.store.LoadDaemonConfig()
		_, isCurrent := s.buildAndCommitProviderCatalogTicket(probeCtx, cfg, cwd, nil, ticket, false)
		if isCurrent {
			s.broadcastProviderSnapshot(nil, cwd)
			return
		}
		// Retry a stale workspace from a fresh reservation and config, never the retired flight.
		s.providerCatalogMu.Lock()
		retired := ticket <= s.providerCatalogFloor
		s.providerCatalogMu.Unlock()
		retry = retired && ctx.Err() == nil && cwd != "" && s.cachedProviderCatalog(cwd) == nil
	}()
	return true
}

// backgroundContext bounds work that outlives the request that asked for it.
func (s *Server) backgroundContext() context.Context {
	if s.bgCtx != nil {
		return s.bgCtx
	}
	return context.Background()
}

// payload renders the catalog as the body of get_providers_snapshot_response.
func (c *providerCatalog) payload(requestID, cwd string, notModified bool) map[string]any {
	if notModified {
		// The envelope still identifies the catalog: the client reuses the cached body and needs
		// the hash to know which one, so a bare notModified would drop the update.
		return map[string]any{
			"requestId":    requestID,
			"generatedAt":  c.generatedAt,
			"notModified":  true,
			"entries":      []any{},
			"snapshotHash": c.hash,
			"fetchedAt":    c.fetchedAt,
		}
	}
	payload := map[string]any{
		"requestId":   requestID,
		"generatedAt": c.generatedAt,
		"entries":     c.entries,
		// snapshotHash lets the client skip re-applying an identical catalog and is what
		// `ifNoneMatch` compares against on the next call.
		"snapshotHash": c.hash,
		// fetchedAt drives the "last refreshed" line in the providers sheet.
		"fetchedAt": c.fetchedAt,
		// compactSnapshot is the same catalog with thinking option lists deduped; the app's
		// provider cache reads it to avoid re-downloading identical option sets.
		"compactSnapshot": c.compact,
	}
	if strings.TrimSpace(cwd) != "" {
		payload["cwd"] = cwd
	}
	return payload
}

func (s *Server) notifyProviderCatalogRefresh() {
	if s.providerCatalogSchedule == nil {
		return
	}
	cfg := s.store.LoadDaemonConfig()
	s.providerCatalogSchedule.setProviders(s.backgroundProviderCatalogIDs(s.buildCatalog(cfg, nil), cfg))
}

func (s *Server) startProviderCatalogRefreshScheduler() {
	ctx := s.backgroundContext()
	s.providerCatalogSchedule = newProviderRefreshSchedule(ctx, providerCatalogRefreshInterval, systemProviderRefreshTimers{}, s.refreshBackgroundProviderCatalog)
	s.notifyProviderCatalogRefresh()
	context.AfterFunc(ctx, s.providerCatalogSchedule.stop)
}

func (s *Server) backgroundProviderCatalogIDs(catalog *providerCatalog, cfg map[string]any) []string {
	configured := providersFromConfig(cfg)
	ids := make([]string, 0, len(catalog.entries))
	for _, entry := range catalog.entries {
		id, _ := entry["provider"].(string)
		enabled, _ := entry["enabled"].(bool)
		if !enabled || id == "" {
			continue
		}
		providerConfig, _ := configured[id].(map[string]any)
		spec := providers.ResolveProviderSpecWithConfig(id, providerConfig)
		if spec.CatalogRefreshPolicy() == providers.CatalogRefreshOnDemand {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

func (s *Server) recordProviderCatalogRefresh(ids []string) {
	if s.providerCatalogSchedule == nil {
		return
	}
	s.notifyProviderCatalogRefresh()
	if len(ids) == 0 {
		cfg := s.store.LoadDaemonConfig()
		ids = s.backgroundProviderCatalogIDs(s.buildCatalog(cfg, nil), cfg)
	}
	s.providerCatalogSchedule.recordRefresh(ids)
}

func (s *Server) refreshBackgroundProviderCatalog(ctx context.Context, provider string) {
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, current := s.rebuildProviderCatalog(probeCtx, s.store.LoadDaemonConfig(), "", []string{provider}, true)
	if current {
		s.broadcastProviderSnapshot([]string{provider}, "")
	}
}
