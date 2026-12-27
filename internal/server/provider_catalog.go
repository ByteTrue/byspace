package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// providerCatalog is the provider snapshot the daemon serves from memory.
//
// It exists because building one is slow: every built-in provider's CLI is executed to decide
// whether it is available, and a cold pi probe spawns the CLI. Node keeps the same state in its
// snapshot manager and answers reads from it.
type providerCatalog struct {
	entries            []map[string]any
	hash               string
	fetchedAt          map[string]string
	generatedAt        string
	compact            map[string]any
	gooseFingerprint   gooseFingerprints
	baseConfigIdentity string
	// metadataModeProviders marks entries whose modes are only static metadata
	// placeholders, not an observed level-scoped runtime inventory.
	metadataModeProviders map[string]bool
}

// A catalog refresh owns short-lived provider processes, not agent runtimes.
// Their working directory can be anywhere inside a managed checkout.
type checkoutProbe struct {
	root   string
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *Server) beginCheckoutProbe(ctx context.Context, cwd string) (context.Context, func()) {
	checkout := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), cwd)
	if !checkout.Owned {
		return ctx, func() {}
	}
	root := worktreeLifecycleKey(checkout.Path)
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if s.pausedCheckouts[root] > 0 {
		return ctx, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	probe := &checkoutProbe{root: root, cancel: cancel, done: make(chan struct{})}
	if s.checkoutProbes == nil {
		s.checkoutProbes = make(map[*checkoutProbe]struct{})
	}
	s.checkoutProbes[probe] = struct{}{}
	return ctx, func() {
		cancel()
		s.providerCatalogMu.Lock()
		delete(s.checkoutProbes, probe)
		close(probe.done)
		s.providerCatalogMu.Unlock()
	}
}

// Stop new probes before draining the current ones. Never hold the catalog
// mutex while a provider exits: the build also takes it to publish its result.
func (s *Server) pauseCheckoutProbes(ctx context.Context, path string) (func(), error) {
	root := worktreeLifecycleKey(path)
	s.providerCatalogMu.Lock()
	if s.pausedCheckouts == nil {
		s.pausedCheckouts = make(map[string]int)
	}
	s.pausedCheckouts[root]++
	var probes []*checkoutProbe
	for probe := range s.checkoutProbes {
		if probe.root == root {
			probes = append(probes, probe)
		}
	}
	s.providerCatalogMu.Unlock()
	resume := func() {
		s.providerCatalogMu.Lock()
		defer s.providerCatalogMu.Unlock()
		s.pausedCheckouts[root]--
		if s.pausedCheckouts[root] == 0 {
			delete(s.pausedCheckouts, root)
		}
	}
	for _, probe := range probes {
		probe.cancel()
	}
	wait, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, probe := range probes {
		select {
		case <-probe.done:
		case <-wait.Done():
			return resume, fmt.Errorf("waiting for provider catalog processes: %w", wait.Err())
		}
	}
	return resume, nil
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
	configs := providersFromConfig(cfg)
	var catalog *providerCatalog
	if discover == nil {
		entries := providers.BuildSnapshotMetadata(s.piCommand, configs)
		catalog = catalogFromEntries(entries)
		catalog.metadataModeProviders = staticMetadataModeProviders(entries, configs)
	} else {
		catalog = catalogFromEntries(providers.BuildSnapshotEntries(discover, s.piCommand, configs))
	}
	catalog.gooseFingerprint = gooseCatalogFingerprint(configs)
	return catalog
}

// staticMetadataModeProviders identifies dynamic providers whose preliminary
// modes in a metadata-only catalog are not an observed runtime inventory.
func staticMetadataModeProviders(entries []map[string]any, configs map[string]any) map[string]bool {
	providersWithPlaceholder := make(map[string]bool)
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		if id == "" {
			continue
		}
		config, _ := configs[id].(map[string]any)
		if spec, _, err := providers.ProviderSpecForLaunch(id, config); err == nil && providers.HasDynamicModes(spec) {
			providersWithPlaceholder[id] = true
		}
	}
	return providersWithPlaceholder
}

func cloneMetadataModeProviders(source map[string]bool) map[string]bool {
	if len(source) == 0 {
		return nil
	}
	cloned := make(map[string]bool, len(source))
	for id, value := range source {
		cloned[id] = value
	}
	return cloned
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
	piConfig, _ := providersFromConfig(cfg)["pi"].(map[string]any)
	piSpec, _, piErr := providers.ProviderSpecForLaunch("pi", piConfig)
	discover := func(providerID string) providers.ProviderCatalog {
		if ctx.Err() != nil {
			return providers.ProviderCatalog{}
		}
		// The registry calls discovery only after enablement and availability are established.
		// An explicit ACP Pi entry must also keep its configured transport.
		if providerID == "pi" && piErr == nil && piSpec.Protocol == "pi-rpc" {
			return providers.ProviderCatalog{Models: s.probePiModelsInCwd(ctx, cwd)}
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
	return providers.ProbeOpenCodeCatalog(ctx, s.homeDir, command, argv[min(1, len(argv)):], s.openCodeModelScope(cwd), s.agentEnv(store.AgentRecord{Provider: providerID}))
}

// Only providers whose catalog depends on the user's own config live here. The result is empty when
// the probe fails or the provider has no runtime discovery, and the caller keeps the spec catalog.
func (s *Server) discoveredModels(ctx context.Context, providerID, cwd string) []sdk.CatalogModel {
	config := s.providerConfigFor(providerID)
	launch := providers.LaunchConfig{Provider: providerID, ProviderConfig: config, Cwd: cwd, Env: s.agentEnv(store.AgentRecord{Provider: providerID})}
	spec, _, err := providers.ProviderSpecForLaunch(providerID, config)
	if err != nil {
		return nil
	}
	switch spec.Protocol {
	case "pi-rpc":
		launch.PiCommand = s.piCommand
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
	case "omp-rpc":
		return providers.ProbeOMPCatalog(ctx, launch).Models
	case "msp":
		return providers.ProbeMuseCatalog(ctx, launch).Models
	case "opencode-http":
		return s.probeOpenCodeCatalogFor(ctx, providerID, config, cwd).Models
	}
	return nil
}

// Even a read-only 'opencode models' can attach an external service and
// its MCP children to the cwd long after the probe exits. Use host discovery
// for a disposable checkout unless it has local OpenCode configuration.
func (s *Server) openCodeModelScope(cwd string) string {
	checkout := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), cwd)
	if !checkout.Owned {
		return cwd
	}
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		for _, name := range []string{"opencode.json", "opencode.jsonc", ".opencode"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				return cwd
			}
		}
		if dir == checkout.Path || dir == filepath.Dir(dir) {
			break
		}
	}
	return ""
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
	spec, config, err := s.resolveConfiguredProvider(rec.Provider)
	if err != nil {
		return "", "", err
	}
	options, err := providers.EffectiveProviderOptions(rec.Provider, config, providerOptionsOf(rec))
	if err != nil {
		return "", "", err
	}
	return spec.ResolveModelIdentity(model, options)
}

func (s *Server) cachedProviderCatalogState(cwd string) (*providerCatalog, []string) {
	s.loadProviderCatalogCache()
	fingerprint := s.invalidateChangedGooseCatalogs()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	catalog := s.providerCatalogs[providerCatalogKey(cwd)]
	if catalog == nil {
		return nil, nil
	}
	return catalog, fingerprint.staleIDs(catalog.gooseFingerprint)
}

func (s *Server) cachedProviderCatalog(cwd string) *providerCatalog {
	catalog, _ := s.cachedProviderCatalogState(cwd)
	return catalog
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
func (s *Server) rebuildProviderCatalogFor(ctx context.Context, cfg map[string]any, cwd string, only []string) (*providerCatalog, bool) {
	return s.rebuildProviderCatalog(ctx, cfg, cwd, only, catalogRefreshManual)
}

func (s *Server) rebuildProviderCatalog(ctx context.Context, cfg map[string]any, cwd string, only []string, reason catalogRefreshReason) (*providerCatalog, bool) {
	s.invalidateChangedGooseCatalogs()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.backgroundContext(), cancel)
	defer stop()
	defer cancel()
	s.providerCatalogMu.Lock()
	if s.providerCatalogInvalidated == nil {
		s.providerCatalogInvalidated = make(chan struct{})
	}
	invalidated := s.providerCatalogInvalidated
	s.providerCatalogMu.Unlock()
	if len(only) == 0 {
		// Metadata enumerates the scope without probing an unrelated launcher. Full builds use the
		// same per-provider flights as partial refreshes, so neither owns a scope-wide probe lock.
		for _, entry := range s.buildCatalog(cfg, nil).entries {
			if id, ok := entry["provider"].(string); ok {
				only = append(only, id)
			}
		}
	}
	results := make(chan bool, len(only))
	seen := make(map[string]bool, len(only))
	for _, id := range only {
		if seen[id] {
			continue
		}
		seen[id] = true
		go func() { results <- s.refreshProviderCatalogEntry(ctx, cfg, cwd, id, reason, invalidated) }()
	}
	committed := false
	for range seen {
		current := <-results
		committed = committed || current
	}
	return s.cachedProviderCatalog(cwd), committed
}

type providerCatalogProviderFlight struct {
	done     chan struct{}
	identity string
}

func (s *Server) providerCatalogRefreshIdentity(cfg map[string]any, id string) string {
	if cfg == nil && s.store != nil {
		cfg = s.store.LoadDaemonConfig()
	}
	var entries map[string]any
	var providerConfig map[string]any
	if cfg != nil {
		entries = providersFromConfig(cfg)
		providerConfig, _ = entries[id].(map[string]any)
	}
	identity := providerLaunchIdentity(providerCatalogLaunch(id, providerConfig, s.piCommand))
	fingerprint := gooseEntryFingerprint(id, providerConfig)
	if fingerprint == "" {
		return identity
	}
	encoded, _ := json.Marshal([]any{identity, fingerprint})
	return string(encoded)
}

func (s *Server) refreshProviderCatalogEntry(ctx context.Context, cfg map[string]any, cwd, id string, reason catalogRefreshReason, invalidated <-chan struct{}) bool {
	key := providerCatalogKey(cwd)
	identity := s.providerCatalogRefreshIdentity(cfg, id)
	for {
		s.providerCatalogMu.Lock()
		if s.providerCatalogCacheClosed || ctx.Err() != nil || invalidated != s.providerCatalogInvalidated {
			s.providerCatalogMu.Unlock()
			return false
		}
		flight := s.providerCatalogProviderRefreshing[key][id]
		sameIdentity := flight != nil && flight.identity == identity
		if flight != nil {
			waitStarted := s.providerCatalogWaitStarted
			s.providerCatalogMu.Unlock()
			if waitStarted != nil {
				waitStarted()
			}
			select {
			case <-ctx.Done():
				return false
			case <-invalidated:
				return false
			case <-flight.done:
			}
			// A caller that observed the same launcher joins the active probe. If the
			// launcher identity changed while that probe was running (for example the
			// configured executable was removed or replaced), its result describes the
			// old launcher and must not answer this refresh. Wait for it to leave the
			// single-flight slot, then probe the current launcher.
			if sameIdentity {
				return false
			}
			continue
		}
		if s.providerCatalogProviderRefreshing == nil {
			s.providerCatalogProviderRefreshing = make(map[string]map[string]*providerCatalogProviderFlight)
		}
		if s.providerCatalogProviderRefreshing[key] == nil {
			s.providerCatalogProviderRefreshing[key] = make(map[string]*providerCatalogProviderFlight)
		}
		nextFlight := &providerCatalogProviderFlight{done: make(chan struct{}), identity: identity}
		s.providerCatalogProviderRefreshing[key][id] = nextFlight
		s.providerCatalogBuildWg.Add(1)
		s.providerCatalogSeq++
		ticket := s.providerCatalogSeq
		s.providerCatalogMu.Unlock()
		defer s.providerCatalogBuildWg.Done()
		defer func() {
			s.providerCatalogMu.Lock()
			if s.providerCatalogProviderRefreshing[key][id] == nextFlight {
				delete(s.providerCatalogProviderRefreshing[key], id)
			}
			close(nextFlight.done)
			s.providerCatalogMu.Unlock()
		}()
		_, current := s.buildAndCommitProviderCatalogTicket(ctx, cfg, cwd, []string{id}, ticket, reason)
		if current {
			s.broadcastProviderSnapshot(cwd)
		}
		return current
	}
}

func (s *Server) buildAndCommitProviderCatalogTicket(ctx context.Context, cfg map[string]any, cwd string, only []string, ticket uint64, reason catalogRefreshReason) (*providerCatalog, bool) {
	s.providerCatalogMu.Lock()
	stopped := ctx.Err() != nil || s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor
	s.providerCatalogMu.Unlock()
	if stopped {
		return s.cachedProviderCatalog(cwd), false
	}
	updatedID := ""
	if len(only) > 0 {
		updatedID = only[0]
	}
	configs := providersFromConfig(cfg)
	fingerprint := func() gooseFingerprints {
		if len(only) == 0 {
			return gooseCatalogFingerprint(configs)
		}
		entry, _ := configs[updatedID].(map[string]any)
		if identity := gooseEntryFingerprint(updatedID, entry); identity != "" {
			return gooseFingerprints{updatedID: identity}
		}
		return nil
	}
	before := fingerprint()
	catalog := s.probeProviderCatalog(ctx, cfg, cwd, updatedID, ticket, reason)
	if catalog == nil {
		return s.cachedProviderCatalog(cwd), false
	}
	if !maps.Equal(before, fingerprint()) {
		return s.cachedProviderCatalog(cwd), false
	}
	key := providerCatalogKey(cwd)
	configHash := providerCatalogConfigHash(cfg, s.piCommand)
	s.catalogCacheWriteMu.Lock()
	defer s.catalogCacheWriteMu.Unlock()
	s.providerCatalogMu.Lock()
	if ctx.Err() != nil || s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor {
		current := s.providerCatalogs[key]
		s.providerCatalogMu.Unlock()
		return current, false
	}
	prior := s.providerCatalogs[key]
	if len(only) > 0 && prior == nil {
		// Building the metadata fallback reads provider metadata files; do it
		// without holding the catalog state lock, then re-check ownership.
		s.providerCatalogMu.Unlock()
		metadata := s.buildCatalog(cfg, nil)
		s.providerCatalogMu.Lock()
		if ctx.Err() != nil || s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor {
			current := s.providerCatalogs[key]
			s.providerCatalogMu.Unlock()
			return current, false
		}
		prior = s.providerCatalogs[key]
		if prior == nil {
			prior = metadata
		}
	}
	if len(only) > 0 {
		if reason == catalogRefreshBackground {
			catalog = preserveBackgroundProviderCatalog(prior, catalog)
		}
		catalog = mergeProviderCatalogEntries(prior, catalog, only)
	} else if prior != nil {
		catalog = preserveFailedProviderCatalogEntries(prior, catalog)
	}
	if len(only) == 0 {
		catalog.gooseFingerprint = before
	} else {
		catalog.gooseFingerprint = maps.Clone(prior.gooseFingerprint)
		if catalog.gooseFingerprint == nil {
			catalog.gooseFingerprint = before
		} else {
			maps.Copy(catalog.gooseFingerprint, before)
		}
	}
	catalog.baseConfigIdentity = configHash
	changed, data := s.commitProviderCatalogLocked(key, ticket, catalog, len(only) > 0, configHash)
	s.providerCatalogMu.Unlock()
	if data != nil {
		s.writeProviderCatalogCache(data)
	}
	return catalog, changed
}

func providerCatalogEntriesByProvider(entries []map[string]any) map[string]map[string]any {
	previous := make(map[string]map[string]any, len(entries))
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		previous[id] = entry
	}
	return previous
}

func preserveProviderCatalogFields(entry, old map[string]any, fields []string, metadataModes bool) {
	if old == nil {
		return
	}
	for _, field := range fields {
		if field == "modes" && metadataModes {
			continue
		}
		if old[field] != nil {
			entry[field] = old[field]
		}
	}
}

func recordMetadataModeProvider(metadata map[string]bool, id string) map[string]bool {
	if metadata == nil {
		metadata = make(map[string]bool)
	}
	metadata[id] = true
	return metadata
}

func clearMetadataModeProvider(metadata map[string]bool, id string) {
	if metadata != nil {
		delete(metadata, id)
	}
}

func normalizeMetadataModeProviders(metadata map[string]bool) map[string]bool {
	if len(metadata) == 0 {
		return nil
	}
	return metadata
}

func providerCatalogFromEntries(entries []map[string]any, generatedAt string, metadata map[string]bool) *providerCatalog {
	return &providerCatalog{
		entries:               entries,
		hash:                  providerSnapshotHash(entries),
		fetchedAt:             providerFetchedAt(entries, generatedAt),
		generatedAt:           generatedAt,
		compact:               providers.BuildCompactSnapshot(entries),
		metadataModeProviders: normalizeMetadataModeProviders(metadata),
	}
}

// Background refreshes must not replace a usable catalog with a transient failure.
func preserveBackgroundProviderCatalog(prior, refreshed *providerCatalog) *providerCatalog {
	previous := providerCatalogEntriesByProvider(prior.entries)
	metadata := cloneMetadataModeProviders(refreshed.metadataModeProviders)
	for i, entry := range refreshed.entries {
		id, _ := entry["provider"].(string)
		old := previous[id]
		if old["status"] == "ready" && (entry["status"] != "ready" || entry["incomplete"] == true) {
			refreshed.entries[i] = old
			if prior.metadataModeProviders[id] {
				metadata = recordMetadataModeProvider(metadata, id)
			}
		}
	}
	refreshed.metadataModeProviders = metadata
	return refreshed
}

func preserveFailedProviderCatalogEntries(prior, refreshed *providerCatalog) *providerCatalog {
	previous := providerCatalogEntriesByProvider(prior.entries)
	entries := make([]map[string]any, 0, len(refreshed.entries))
	metadata := make(map[string]bool)
	for _, entry := range refreshed.entries {
		id, _ := entry["provider"].(string)
		old := previous[id]
		if entry["error"] != nil && old != nil {
			preserveProviderCatalogFields(entry, old, []string{"models", "modes", "shownModels", "fetchedAt"}, prior.metadataModeProviders[id])
		}
		entries = append(entries, entry)
	}
	return providerCatalogFromEntries(entries, refreshed.generatedAt, metadata)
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
	metadata := cloneMetadataModeProviders(prior.metadataModeProviders)
	entries := make([]map[string]any, 0, len(prior.entries))
	for _, old := range prior.entries {
		id, _ := old["provider"].(string)
		next := updated[id]
		if !wanted[id] || next == nil {
			entries = append(entries, old)
			continue
		}
		if next["error"] != nil {
			delete(next, "fetchedAt")
			preserveProviderCatalogFields(next, old, []string{"models", "modes", "shownModels"}, prior.metadataModeProviders[id])
			if ts, ok := old["fetchedAt"]; ok {
				next["fetchedAt"] = ts
			}
			clearMetadataModeProvider(metadata, id)
		} else if refreshed.metadataModeProviders[id] {
			metadata = recordMetadataModeProvider(metadata, id)
		} else {
			clearMetadataModeProvider(metadata, id)
		}
		entries = append(entries, next)
		delete(updated, id)
	}
	for _, next := range refreshed.entries {
		id, _ := next["provider"].(string)
		if updated[id] != nil {
			entries = append(entries, next)
			if refreshed.metadataModeProviders[id] {
				metadata = recordMetadataModeProvider(metadata, id)
			} else {
				clearMetadataModeProvider(metadata, id)
			}
			delete(updated, id)
		}
	}
	return providerCatalogFromEntries(entries, refreshed.generatedAt, metadata)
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
	cfg := s.store.LoadDaemonConfig()
	fingerprint := gooseCatalogFingerprint(providersFromConfig(cfg))
	if catalog.gooseFingerprint != nil && !maps.Equal(catalog.gooseFingerprint, fingerprint) {
		return false
	}
	catalog.gooseFingerprint = fingerprint
	configHash := providerCatalogConfigHash(cfg, s.piCommand)
	catalog.baseConfigIdentity = configHash
	key := providerCatalogKey(cwd)
	s.catalogCacheWriteMu.Lock()
	defer s.catalogCacheWriteMu.Unlock()
	s.providerCatalogMu.Lock()
	changed, data := s.commitProviderCatalogLocked(key, ticket, catalog, false, configHash)
	s.providerCatalogMu.Unlock()
	if changed && data != nil {
		s.writeProviderCatalogCache(data)
	}
	return changed
}

// Targeted commits merge under the same lock; a newer unrelated result is not a reason to drop one.
// The cache bytes are encoded here but written by the caller after providerCatalogMu is released.
func (s *Server) commitProviderCatalogLocked(key string, ticket uint64, catalog *providerCatalog, targeted bool, configHash string) (bool, []byte) {
	if s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor || (!targeted && ticket <= s.providerCatalogPublished[key]) {
		return false, nil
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
	data, ok := s.providerCatalogCacheDataLocked(configHash)
	if !ok {
		data = nil
	}
	return true, data
}

// Goose metadata files belong to the Goose provider. Drop only stale Goose entries and keep every
// other provider's cached discovery, including shared global probe results. Any actual provider
// configuration change still takes the full invalidation path.
func (current gooseFingerprints) filter(entries []map[string]any, metadata map[string]bool, previous gooseFingerprints) ([]map[string]any, map[string]bool, gooseFingerprints) {
	filtered := make([]map[string]any, 0, len(entries))
	metadata = cloneMetadataModeProviders(metadata)
	valid := maps.Clone(previous)
	for id, identity := range valid {
		if current[id] != identity {
			delete(valid, id)
		}
	}
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		if current[id] != previous[id] {
			delete(metadata, id)
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered, metadata, valid
}

func (s *Server) dropStaleGooseCatalogEntriesLocked(current gooseFingerprints, configIdentity string) {
	for key, catalog := range s.providerCatalogs {
		if catalog == nil || maps.Equal(catalog.gooseFingerprint, current) {
			continue
		}
		entries, metadata, valid := current.filter(catalog.entries, catalog.metadataModeProviders, catalog.gooseFingerprint)
		if len(entries) == len(catalog.entries) {
			continue
		}
		if len(entries) == 0 {
			delete(s.providerCatalogs, key)
			delete(s.providerCatalogDiscovered, key)
			delete(s.providerCatalogPublished, key)
			continue
		}
		updated := providerCatalogFromEntries(entries, catalog.generatedAt, metadata)
		updated.gooseFingerprint = valid
		updated.baseConfigIdentity = configIdentity
		s.providerCatalogs[key] = updated
	}
}

// invalidateProviderCatalogs drops every scope, and makes every build already running stale.
//
// A providers-config edit is global: the same entry decides availability, models and modes in the
// host catalog and in every workspace-scoped one. Rebuilding only the host scope left the
// workspace catalogs serving the provider exactly as it was before the edit, so a client that had
// already read the scoped catalog kept seeing a provider the user had just disabled.
func (s *Server) invalidateProviderCatalogs() {
	s.invalidateProviderAvailability(nil)
	s.catalogCacheWriteMu.Lock()
	defer s.catalogCacheWriteMu.Unlock()
	s.providerCatalogPublishMu.Lock()
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed {
		s.providerCatalogMu.Unlock()
		s.providerCatalogPublishMu.Unlock()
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
	s.providerCatalogProviderRefreshing = make(map[string]map[string]*providerCatalogProviderFlight)
	s.providerCatalogProbes.shared = nil
	s.providerCatalogCacheLoaded = true
	s.providerCatalogMu.Unlock()
	s.providerCatalogPublishMu.Unlock()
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
	catalog, gooseStale := s.cachedProviderCatalogState(cwd)
	if catalog != nil {
		if len(gooseStale) > 0 {
			s.startGooseCatalogRefresh(cwd, gooseStale)
		}
		return catalog
	}
	// A workspace without its own catalog reads the host one without waiting for a probe. Build its
	// own snapshot in the background because provider discovery can differ between checkouts.
	if cwd != "" {
		host, hostGooseStale := s.cachedProviderCatalogState("")
		if host != nil {
			if len(hostGooseStale) > 0 {
				s.startGooseCatalogRefresh("", hostGooseStale)
			}
			s.startProviderCatalogBuild(cwd)
			return host
		}
	}
	catalog, stored := s.cacheStaticProviderCatalog(cwd)
	if stored {
		s.startProviderCatalogBuild(cwd)
	}
	return catalog
}

func (s *Server) startGooseCatalogRefresh(cwd string, ids []string) {
	ctx := s.backgroundContext()
	if ctx.Err() != nil {
		return
	}
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed {
		s.providerCatalogMu.Unlock()
		return
	}
	s.providerCatalogBuildWg.Add(1)
	s.providerCatalogMu.Unlock()
	go func() {
		defer s.providerCatalogBuildWg.Done()
		if ctx.Err() != nil {
			return
		}
		cfg := s.store.LoadDaemonConfig()
		_, _ = s.rebuildProviderCatalog(ctx, cfg, cwd, ids, catalogRefreshManual)
	}()
}

// cacheStaticProviderCatalog stores the spec-only catalog unless a probing build got there first.
//
// Storing it is what keeps a burst of cold requests from each running the availability probes, and
// what lets `providerCatalogOrBuild` tell "no catalog yet" from "cache is warm". It reports whether
// this call stored the catalog, which is also when a background build has to start.
func (s *Server) cacheStaticProviderCatalog(cwd string) (*providerCatalog, bool) {
	cfg := s.store.LoadDaemonConfig()
	catalog := s.buildCatalog(cfg, nil)
	catalog.baseConfigIdentity = providerCatalogConfigHash(cfg, s.piCommand)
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
// lands. One warmup per scope at a time; its providers join any active partial refreshes.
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
		if ctx.Err() != nil {
			return
		}
		cfg := s.store.LoadDaemonConfig()
		probeCtx, finish := s.beginCheckoutProbe(ctx, cwd)
		if finish == nil {
			return
		}
		_, isCurrent := s.rebuildProviderCatalog(probeCtx, cfg, cwd, nil, catalogRefreshWarmup)
		finish()
		if probeCtx.Err() == context.Canceled {
			return
		}
		if isCurrent {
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

// payload renders the catalog as the body of provider.snapshot.get.response.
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
		spec, _, err := providers.ProviderSpecForLaunch(id, providerConfig)
		if err != nil || spec.CatalogRefreshPolicy() == providers.CatalogRefreshOnDemand {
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
	s.rebuildProviderCatalog(ctx, s.store.LoadDaemonConfig(), "", []string{provider}, catalogRefreshBackground)
}
