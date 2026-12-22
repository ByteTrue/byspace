package server

import (
	"context"
	"fmt"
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
	entries     []map[string]any
	hash        string
	fetchedAt   map[string]string
	generatedAt string
	compact     map[string]any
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
	entries := providers.BuildSnapshotEntries(discover, s.piCommand, providersFromConfig(cfg))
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
	piModels := s.probePiModelsInCwd(ctx, cwd)
	return s.buildCatalog(cfg, func(providerID string) providers.ProviderCatalog {
		if ctx.Err() != nil {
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
	switch providerID {
	case "pi", "codex", "opencode":
		return providers.ProviderCatalog{Models: s.discoveredModels(ctx, providerID, cwd)}
	}
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	catalog, err := providers.FetchACPProviderCatalog(probeCtx, providerID, s.providerConfigFor(providerID), cwd)
	if err != nil {
		return providers.ProviderCatalog{}
	}
	return catalog
}

// discoveredModels asks a provider for the models it actually offers right now.
//
// Only providers whose catalog depends on the user's own config live here. The result is empty when
// the probe fails or the provider has no runtime discovery, and the caller keeps the spec catalog.
func (s *Server) discoveredModels(ctx context.Context, providerID, cwd string) []sdk.CatalogModel {
	switch providerID {
	case "pi":
		return s.probePiModelsInCwd(ctx, cwd)
	case "codex":
		spec, argv := providers.ProviderSpecForLaunch(providerID, s.providerConfigFor(providerID))
		command := spec.Binary
		if len(argv) > 0 {
			command = argv[0]
		}
		models, err := providers.ProbeCodexModels(ctx, command, cwd, s.agentEnv(store.AgentRecord{Provider: providerID}))
		if err != nil {
			return nil
		}
		return models
	case "opencode":
		spec, argv := providers.ProviderSpecForLaunch(providerID, s.providerConfigFor(providerID))
		command := spec.Binary
		if len(argv) > 0 {
			command = argv[0]
		}
		return providers.ProbeOpenCodeModels(ctx, command, s.openCodeModelScope(cwd))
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
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	return s.providerCatalogs[providerCatalogKey(cwd)]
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

// rebuildProviderCatalog builds a fresh catalog and caches it, unless it went stale while it
// probed: a build that started later already cached its catalog, or a providers edit happened. It
// reports whether the catalog is current.
//
// Builds take a second or more, so two overlap whenever a config edit lands during one (adding a
// provider right after removing one). Caching whichever finished last let the older catalog
// overwrite the newer and broadcast a provider list without the provider just added. Node's
// snapshot manager drops results from a superseded registry generation the same way.
func (s *Server) rebuildProviderCatalog(ctx context.Context, cfg map[string]any, cwd string) (*providerCatalog, bool) {
	ticket := s.beginProviderCatalogBuild()
	catalog := s.buildProviderCatalog(ctx, cfg, cwd)
	if ctx.Err() == context.Canceled {
		return nil, false
	}
	return catalog, s.commitProviderCatalog(cwd, ticket, catalog)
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
// would outlive it.
//
// The build is deliberately not registered on bgWg. Close cancels the background context, which
// stops an in-flight build, and closeProviderCatalogCache rejects a late write — but registering
// it would make every shutdown wait for a provider probe that takes seconds, and a restart must
// not hang behind one.
func (s *Server) startProviderCatalogBuild(cwd string) bool {
	if s.backgroundContext().Err() != nil {
		return false
	}
	key := providerCatalogKey(cwd)
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed || s.providerCatalogBuilding[key] {
		s.providerCatalogMu.Unlock()
		return false
	}
	if s.providerCatalogBuilding == nil {
		s.providerCatalogBuilding = make(map[string]bool)
	}
	s.providerCatalogBuilding[key] = true
	s.providerCatalogMu.Unlock()

	go func() {
		defer func() {
			s.providerCatalogMu.Lock()
			delete(s.providerCatalogBuilding, key)
			s.providerCatalogMu.Unlock()
		}()
		ctx := s.backgroundContext()
		if ctx.Err() != nil {
			return
		}
		probeTimeout := s.providerCatalogProbeTimeout
		if probeTimeout == 0 {
			probeTimeout = 30 * time.Second
		}
		for {
			// An invalidated attempt may have consumed its deadline, so each retry gets a fresh one.
			probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			isCurrent := s.pushProviderSnapshot(probeCtx, s.store.LoadDaemonConfig(), nil, cwd)
			cancel()
			isServerStopped := ctx.Err() != nil
			isHostBuild := cwd == ""
			hasReplacement := s.cachedProviderCatalog(cwd) != nil
			if isCurrent || isServerStopped || isHostBuild || hasReplacement {
				return
			}
			// Host invalidation is followed by a synchronous refresh. Workspace fallback has no such
			// replacement, so retry while this goroutine owns the single-flight marker.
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
