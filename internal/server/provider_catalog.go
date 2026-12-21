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
	gooseFingerprint := gooseCatalogFingerprint(providersFromConfig(cfg))
	entries := providers.BuildSnapshotEntries(discover, s.piCommand, providersFromConfig(cfg))
	for _, entry := range entries {
		if entry["error"] != nil {
			delete(entry, "fetchedAt")
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return &providerCatalog{
		entries:          entries,
		hash:             providerSnapshotHash(entries),
		fetchedAt:        providerFetchedAt(entries, now),
		generatedAt:      now,
		compact:          providers.BuildCompactSnapshot(entries),
		gooseFingerprint: gooseFingerprint,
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
	var piModels []pi.CatalogModel
	if !selective || wanted["pi"] {
		piModels = s.probePiModelsInCwd(ctx, cwd)
	}
	return s.buildCatalog(cfg, func(providerID string) providers.ProviderCatalog {
		if selective && !wanted[providerID] {
			return providers.ProviderCatalog{}
		}
		// Pi was just probed (its catalog drives the naming model too); do not spawn it twice.
		if providerID == "pi" {
			return providers.ProviderCatalog{Models: piModels}
		}
		return s.discoveredProviderCatalog(ctx, providerID, cwd)
	})
}

func (s *Server) discoveredProviderCatalog(ctx context.Context, providerID, cwd string) providers.ProviderCatalog {
	config := s.providerConfigFor(providerID)
	spec, _ := providers.ProviderSpecForLaunch(providerID, config)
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
	_, command, argv := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: providerID, ProviderConfig: config})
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
	_, command, argv := providers.ResolveProviderLaunch(providers.LaunchConfig{Provider: providerID, ProviderConfig: config})
	return providers.ProbeOpenCodeCatalog(ctx, s.homeDir, command, argv[min(1, len(argv)):], cwd, s.agentEnv(store.AgentRecord{Provider: providerID}))
}

// Only providers whose catalog depends on the user's own config live here. The result is empty when
// the probe fails or the provider has no runtime discovery, and the caller keeps the spec catalog.
func (s *Server) discoveredModels(ctx context.Context, providerID, cwd string) []sdk.CatalogModel {
	config := s.providerConfigFor(providerID)
	launch := providers.LaunchConfig{Provider: providerID, ProviderConfig: config, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: providerID})}
	spec, _ := providers.ProviderSpecForLaunch(providerID, config)
	switch spec.Protocol {
	case "pi-rpc":
		if providerID == "pi" {
			launch.CommandOverride = s.piCommand
		}
		return s.probePiLaunch(ctx, launch)
	case "codex-rpc":
		_, command, argv := providers.ResolveProviderLaunch(launch)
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

// providerConfigFor returns the daemon-config entry for one provider, or nil.
//
// The saved entry decides `extends` and the launch argv, and a provider the user added exists only
// here — `GetProviderSpec` cannot know about it.
func (s *Server) providerConfigFor(providerID string) map[string]any {
	providersCfg := providersFromConfig(s.store.LoadDaemonConfig())
	if providersCfg == nil {
		return nil
	}
	entry, _ := providersCfg[providerID].(map[string]any)
	return entry
}

func (s *Server) resolveAgentModel(rec store.AgentRecord, model string) (string, string, error) {
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, s.providerConfigFor(rec.Provider))
	return spec.ResolveModelIdentity(model, providerOptionsOf(rec))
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

// rebuildProviderCatalogFor builds and caches a fresh catalog for one scope. When only is non-empty,
// it probes and merges only those providers; overlapping refreshes in that scope wait for the active
// build to finish before starting their own probe.
func (s *Server) rebuildProviderCatalogFor(ctx context.Context, cfg map[string]any, cwd string, only []string) (*providerCatalog, bool) {
	key := providerCatalogKey(cwd)
	for {
		s.providerCatalogMu.Lock()
		if s.providerCatalogCacheClosed {
			cached := s.providerCatalogs[key]
			s.providerCatalogMu.Unlock()
			return cached, false
		}
		if s.providerCatalogRefreshing == nil {
			s.providerCatalogRefreshing = make(map[string]chan struct{})
		}
		if wait := s.providerCatalogRefreshing[key]; wait != nil {
			waitStarted := s.providerCatalogWaitStarted
			s.providerCatalogMu.Unlock()
			if waitStarted != nil {
				waitStarted()
			}
			select {
			case <-ctx.Done():
				return s.cachedProviderCatalog(cwd), false
			case <-wait:
				continue
			}
		}
		wait := make(chan struct{})
		s.providerCatalogRefreshing[key] = wait
		s.providerCatalogBuildWg.Add(1)
		s.providerCatalogMu.Unlock()

		defer s.providerCatalogBuildWg.Done()
		defer func() {
			s.providerCatalogMu.Lock()
			delete(s.providerCatalogRefreshing, key)
			close(wait)
			s.providerCatalogMu.Unlock()
		}()
		break
	}

	return s.buildAndCommitProviderCatalog(ctx, cfg, cwd, only)
}

func (s *Server) buildAndCommitProviderCatalog(ctx context.Context, cfg map[string]any, cwd string, only []string) (*providerCatalog, bool) {
	ticket := s.beginProviderCatalogBuild()
	build := s.buildProviderCatalogFor
	if s.providerCatalogBuilder != nil {
		build = s.providerCatalogBuilder
	}
	gooseFingerprint := gooseCatalogFingerprint(providersFromConfig(cfg))
	catalog := build(ctx, cfg, cwd, only)
	if len(only) > 0 {
		prior := s.cachedProviderCatalog(cwd)
		if prior == nil {
			prior = s.buildCatalog(cfg, nil)
		}
		catalog = mergeProviderCatalogEntries(prior, catalog, only)
	} else if prior := s.cachedProviderCatalog(cwd); prior != nil {
		catalog = preserveFailedProviderCatalogEntries(prior, catalog)
	}
	catalog.gooseFingerprint = gooseFingerprint
	return catalog, s.commitProviderCatalog(cwd, ticket, catalog)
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
	if s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor || ticket <= s.providerCatalogPublished[key] {
		return false
	}
	if s.providerCatalogPublished == nil {
		s.providerCatalogPublished = make(map[string]uint64)
	}
	s.providerCatalogPublished[key] = ticket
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
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if s.providerCatalogCacheClosed {
		return
	}
	s.providerCatalogs = make(map[string]*providerCatalog)
	s.providerCatalogDiscovered = make(map[string]bool)
	s.providerCatalogFloor = s.providerCatalogSeq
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
	if s.providerCatalogCacheClosed || s.providerCatalogRefreshing[key] != nil {
		s.providerCatalogMu.Unlock()
		return false
	}
	if s.providerCatalogRefreshing == nil {
		s.providerCatalogRefreshing = make(map[string]chan struct{})
	}
	wait := make(chan struct{})
	s.providerCatalogRefreshing[key] = wait
	s.providerCatalogBuildWg.Add(1)
	s.providerCatalogMu.Unlock()

	go func() {
		defer s.providerCatalogBuildWg.Done()
		defer func() {
			s.providerCatalogMu.Lock()
			if s.providerCatalogRefreshing[key] == wait {
				delete(s.providerCatalogRefreshing, key)
				close(wait)
			}
			s.providerCatalogMu.Unlock()
		}()
		probeTimeout := s.providerCatalogProbeTimeout
		if probeTimeout == 0 {
			probeTimeout = 30 * time.Second
		}
		for {
			if ctx.Err() != nil {
				return
			}
			probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			cfg := s.store.LoadDaemonConfig()
			catalog, isCurrent := s.buildAndCommitProviderCatalog(probeCtx, cfg, cwd, nil)
			cancel()
			if isCurrent {
				s.broadcastProviderSnapshot(catalog, nil, cwd)
				return
			}
			if ctx.Err() != nil || cwd == "" || s.cachedProviderCatalog(cwd) != nil {
				return
			}
			// Workspace invalidation has no synchronous replacement; retry while this goroutine
			// holds the shared scope marker, so manual and scheduled refreshes cannot overlap it.
		}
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

const providerCatalogRefreshInterval = 30 * time.Minute
const providerCatalogRefreshStagger = 15 * time.Second

func (s *Server) notifyProviderCatalogRefresh() {
	if s.providerCatalogRefreshWake == nil {
		return
	}
	select {
	case s.providerCatalogRefreshWake <- struct{}{}:
	default:
	}
}

func (s *Server) startProviderCatalogRefreshScheduler() {
	if s.providerCatalogRefreshWake == nil {
		s.providerCatalogRefreshWake = make(chan struct{}, 1)
	}
	go runProviderCatalogRefreshSchedule(s.backgroundContext(), s.providerCatalogRefreshWake, s.refreshBackgroundProviderCatalogs, time.After)
}

func runProviderCatalogRefreshSchedule(ctx context.Context, wake <-chan struct{}, refresh func(context.Context), after func(time.Duration) <-chan time.Time) {
	tick := after(providerCatalogRefreshStagger)
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			tick = after(providerCatalogRefreshStagger)
		case <-tick:
			refresh(ctx)
			tick = after(providerCatalogRefreshStagger)
		}
	}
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
		spec, _ := providers.ProviderSpecForLaunch(id, providerConfig)
		if spec.CatalogRefreshPolicy() == providers.CatalogRefreshOnDemand {
			continue
		}
		ids = append(ids, id)
	}
	return ids
}

func (s *Server) recordProviderCatalogRefresh(ids []string) {
	catalog := s.cachedProviderCatalog("")
	if catalog == nil {
		return
	}
	backgroundIDs := s.backgroundProviderCatalogIDs(catalog, s.store.LoadDaemonConfig())
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	now := time.Now()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if s.providerCatalogRefreshLast == nil {
		s.providerCatalogRefreshLast = make(map[string]time.Time, len(backgroundIDs))
	}
	for _, id := range backgroundIDs {
		if len(wanted) == 0 || wanted[id] {
			s.providerCatalogRefreshLast[id] = now
		}
	}
}

func (s *Server) refreshBackgroundProviderCatalogs(ctx context.Context) {
	catalog := s.cachedProviderCatalog("")
	if catalog == nil {
		return
	}
	cfg := s.store.LoadDaemonConfig()
	ids := s.backgroundProviderCatalogIDs(catalog, cfg)
	now := time.Now()
	provider := ""
	oldest := now
	s.providerCatalogMu.Lock()
	if s.providerCatalogRefreshLast == nil {
		s.providerCatalogRefreshLast = make(map[string]time.Time, len(ids))
	}
	current := make(map[string]bool, len(ids))
	for _, id := range ids {
		current[id] = true
		last, exists := s.providerCatalogRefreshLast[id]
		if !exists {
			s.providerCatalogRefreshLast[id] = now
			continue
		}
		if now.Sub(last) < providerCatalogRefreshInterval {
			continue
		}
		if provider == "" || last.Before(oldest) {
			provider = id
			oldest = last
		}
	}
	for id := range s.providerCatalogRefreshLast {
		if !current[id] {
			delete(s.providerCatalogRefreshLast, id)
		}
	}
	if provider != "" {
		s.providerCatalogRefreshLast[provider] = now
	}
	s.providerCatalogMu.Unlock()
	if provider == "" || ctx.Err() != nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	s.pushProviderSnapshot(probeCtx, cfg, []string{provider}, "")
	cancel()
}
