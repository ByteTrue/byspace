package server

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

const providerCatalogProbeLimit = 4

type catalogRefreshReason uint8

const (
	catalogRefreshManual catalogRefreshReason = iota
	catalogRefreshWarmup
	catalogRefreshBackground
	catalogRefreshReuse
)

type providerCatalogSharedProbe struct {
	done    chan struct{}
	catalog *providerCatalog
}

func providerCatalogIsGlobal(cfg map[string]any, id string) bool {
	config, _ := providersFromConfig(cfg)[id].(map[string]any)
	spec, _, err := providers.ProviderSpecForLaunch(id, config)
	return err == nil && spec.CatalogIsGlobal()
}

// Entry maps are private to each merge; a failed probe can inherit different last-good fields
// in different scopes without mutating the shared discovery result.
func cloneProviderCatalog(catalog *providerCatalog) *providerCatalog {
	if catalog == nil {
		return nil
	}
	copy := *catalog
	copy.entries = make([]map[string]any, len(catalog.entries))
	for i, entry := range catalog.entries {
		copy.entries[i] = maps.Clone(entry)
	}
	return &copy
}

func reusableProviderCatalog(catalog *providerCatalog) bool {
	if catalog == nil {
		return false
	}
	for _, entry := range catalog.entries {
		if entry["error"] != nil || entry["incomplete"] == true {
			return false
		}
	}
	return true
}

// Limits are shared across scopes and generations. Retiring a flight must not release its
// capacity until the old process really exits, even if it ignores cancellation.
type providerCatalogProbeState struct {
	slots     chan struct{}
	providers map[string]chan struct{}
	shared    map[string]*providerCatalogSharedProbe
}

func acquireProviderCatalogSlot(ctx context.Context, invalidated <-chan struct{}, slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-invalidated:
		return false
	}
}

func (s *Server) probeProviderCatalog(ctx context.Context, cfg map[string]any, cwd, id string, ticket uint64, reason catalogRefreshReason) *providerCatalog {
	if _, declared := s.providerCredentials[id]; declared || !providerCatalogIsGlobal(cfg, id) {
		return s.runProviderCatalogProbe(ctx, cfg, cwd, id, ticket)
	}
	configs := providersFromConfig(cfg)
	config, _ := configs[id].(map[string]any)
	launch := providerCatalogLaunch(id, config, s.piCommand)
	identityParts := []any{id, config, providerLaunchIdentity(launch)}
	if fingerprint := gooseEntryFingerprint(id, config); fingerprint != "" {
		identityParts = append(identityParts, fingerprint)
	}
	identity, _ := json.Marshal(identityParts)
	key := string(identity)
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor || ctx.Err() != nil {
		s.providerCatalogMu.Unlock()
		return nil
	}
	state := &s.providerCatalogProbes
	if state.shared == nil {
		state.shared = make(map[string]*providerCatalogSharedProbe)
	}
	invalidated := s.providerCatalogInvalidated
	previous := state.shared[key]
	if previous != nil {
		select {
		case <-previous.done:
			if reason == catalogRefreshReuse || (reason == catalogRefreshWarmup && reusableProviderCatalog(previous.catalog)) {
				catalog := cloneProviderCatalog(previous.catalog)
				s.providerCatalogMu.Unlock()
				return catalog
			}
		default:
			waitStarted := s.providerCatalogWaitStarted
			s.providerCatalogMu.Unlock()
			if waitStarted != nil {
				waitStarted()
			}
			select {
			case <-ctx.Done():
				return nil
			case <-invalidated:
				return nil
			case <-previous.done:
				return cloneProviderCatalog(previous.catalog)
			}
		}
	}
	probe := &providerCatalogSharedProbe{done: make(chan struct{})}
	state.shared[key] = probe
	s.providerCatalogMu.Unlock()
	catalog := s.runProviderCatalogProbe(ctx, cfg, cwd, id, ticket)
	s.providerCatalogMu.Lock()
	if ticket > s.providerCatalogFloor && !s.providerCatalogCacheClosed {
		probe.catalog = catalog
	}
	close(probe.done)
	s.providerCatalogMu.Unlock()
	return cloneProviderCatalog(catalog)
}

func (s *Server) runProviderCatalogProbe(ctx context.Context, cfg map[string]any, cwd, id string, ticket uint64) *providerCatalog {
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed || ticket <= s.providerCatalogFloor {
		s.providerCatalogMu.Unlock()
		return nil
	}
	state := &s.providerCatalogProbes
	if state.slots == nil {
		state.slots = make(chan struct{}, providerCatalogProbeLimit)
		state.providers = make(map[string]chan struct{})
	}
	if state.providers[id] == nil {
		state.providers[id] = make(chan struct{}, 1)
	}
	providerSlot, slots := state.providers[id], state.slots
	invalidated := s.providerCatalogInvalidated
	s.providerCatalogMu.Unlock()

	// Queue by provider before taking global capacity: one slow provider's many workspaces
	// cannot occupy every slot while unrelated providers wait behind it.
	if !acquireProviderCatalogSlot(ctx, invalidated, providerSlot) {
		return nil
	}
	defer func() { <-providerSlot }()
	if !acquireProviderCatalogSlot(ctx, invalidated, slots) {
		return nil
	}
	defer func() { <-slots }()

	probeTimeout := s.providerCatalogProbeTimeout
	if probeTimeout == 0 {
		probeTimeout = 30 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	go func() {
		select {
		case <-invalidated:
			cancel()
		case <-probeCtx.Done():
		}
	}()
	if probeCtx.Err() != nil {
		return nil
	}
	select {
	case <-invalidated:
		return nil
	default:
	}
	build := s.buildProviderCatalogFor
	if s.providerCatalogBuilder != nil {
		build = s.providerCatalogBuilder
	}
	catalog := build(probeCtx, cfg, cwd, []string{id})
	if probeCtx.Err() != nil {
		return nil
	}
	return catalog
}
