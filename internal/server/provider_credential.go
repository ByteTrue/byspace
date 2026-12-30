package server

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// A declaration belongs to a trusted adapter, never to a client-supplied
// config field. No live adapter opts in here. One setting per instance.
type providerCredential struct {
	server        *Server
	id, base, env string
	required      bool
	argv          []string
	// Invalidate dependent inspection and catalog results after commit.
	invalidate func(string)
}

// Sensitive input stays out of response DTOs, generic patches and events.
type credentialChange struct {
	field    string
	expected store.CredentialPresence
	value    *string
	clear    bool
}

var errCredentialDenied = errors.New("provider setting unavailable")

func (f providerCredential) owner() (store.ProviderInstance, error) {
	if f.server == nil || f.env == "" || f.id == "" || f.base == "" {
		return store.ProviderInstance{}, errCredentialDenied
	}
	owner, err := f.server.store.ProviderInstance(f.id)
	if err != nil || owner.Base() != f.base {
		return store.ProviderInstance{}, errCredentialDenied
	}
	return owner, nil
}

// Use the existing daemon config permission and scope decisions. Registry
// changes invalidate the captured admission before commit and delivery.
func (f providerCredential) admission(ctx context.Context, sink frameSink, operation string) func() bool {
	s := f.server
	session := s.requestSessionContext(ctx, sink)
	allowed, _ := s.sinkScopeAllowsForRequest(ctx, sink, operation, nil)
	return func() bool {
		return ctx.Err() == nil && allowed && session.principal.Authorization().AllowsInbound(operation) && s.accessCurrent(session)
	}
}

func (f providerCredential) read(ctx context.Context, sink frameSink) (store.CredentialPresence, error) {
	allowed := f.admission(ctx, sink, "daemon.config.get.request")
	if !allowed() {
		return store.CredentialPresence{}, errCredentialDenied
	}
	owner, err := f.owner()
	if err != nil {
		return store.CredentialPresence{}, err
	}
	state, err := owner.CredentialPresence()
	if err != nil || !allowed() {
		return store.CredentialPresence{}, errCredentialDenied
	}
	return state, nil
}

func (f providerCredential) change(ctx context.Context, sink frameSink, input credentialChange) (store.CredentialPresence, error) {
	allowed := f.admission(ctx, sink, "daemon.config.set.request")
	if !allowed() || f.invalidate == nil || input.field != "apiKey" || input.clear == (input.value != nil) {
		return store.CredentialPresence{}, errCredentialDenied
	}
	owner, err := f.owner()
	if err != nil {
		return store.CredentialPresence{}, err
	}
	state, err := owner.ChangeCredential(input.expected, input.value, allowed)
	if err != nil {
		return store.CredentialPresence{}, errCredentialDenied
	}
	f.server.invalidateProviderAvailability([]string{f.id})
	f.invalidate(f.id)
	if !allowed() {
		return store.CredentialPresence{}, errCredentialDenied
	}
	return state, nil
}

// withProcess is only for a declared adapter's dependent probe or launch.
// Verify the complete trusted command before applying the secret. Neither
// diagnostic nor inspection code receives a credential-bearing launch.
func (f providerCredential) withProcess(expected store.CredentialPresence, cwd string, run func(providers.LaunchConfig) error) error {
	owner, err := f.owner()
	if err != nil || owner.Generation() != expected.Generation {
		return errCredentialDenied
	}
	config, err := f.server.store.LoadDaemonConfigChecked()
	if err != nil {
		return errCredentialDenied
	}
	resolved, err := selectProvider(f.id, config)
	if err != nil {
		return errCredentialDenied
	}
	return f.applyToLaunch(owner, expected, f.server.providerLaunchConfig(f.id, resolved.Config(), cwd), run)
}

func (f providerCredential) applyToLaunch(owner store.ProviderInstance, expected store.CredentialPresence, launch providers.LaunchConfig, run func(providers.LaunchConfig) error) error {
	_, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil || len(f.argv) == 0 || f.argv[0] != command || !slices.Equal(f.argv, argv) {
		return errCredentialDenied
	}
	launch.Env = slices.DeleteFunc(slices.Clone(launch.Env), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		return strings.EqualFold(key, f.env)
	})
	if err := owner.ApplyCredential(expected, f.required, func(value string) {
		launch.Env = setEnv(launch.Env, f.env, value)
	}); err != nil {
		return err
	}
	if err := run(launch); err != nil {
		return errors.New("provider operation failed")
	}
	return nil
}

// publicConfig sanitizes both the flattened view and any retained disk-shaped
// copies. On an incoming ordinary patch the boolean means reject, not merge.
// Leave raw daemon settings untouched for existing runtime resolution.
func (f providerCredential) publicConfig(view map[string]any) (map[string]any, bool) {
	result := maps.Clone(view)
	protected := false
	for _, section := range []string{"daemon", "agents"} {
		if nested, ok := view[section].(map[string]any); ok {
			if safe, found := f.publicConfig(nested); found {
				result[section] = safe
				protected = true
			}
		}
	}
	entries, _ := view["providers"].(map[string]any)
	entry, _ := entries[f.id].(map[string]any)
	if entry != nil {
		clean, found := f.sanitizeEntry(entry)
		if found {
			safe := maps.Clone(entries)
			safe[f.id] = clean
			result["providers"] = safe
			protected = true
		}
	}
	return result, protected
}

func (f providerCredential) sanitizeEntry(entry map[string]any) (map[string]any, bool) {
	out := maps.Clone(entry)
	found := false
	for key, value := range entry {
		if strings.EqualFold(key, "apiKey") || strings.EqualFold(key, f.env) {
			delete(out, key)
			found = true
			continue
		}
		if nested, ok := value.(map[string]any); ok {
			if clean, changed := f.sanitizeEntry(nested); changed {
				out[key] = clean
				found = true
			}
		}
	}
	return out, found
}

// Only the registered adapter may choose a process that receives the value.
// Recheck the saved launch and owner after any deferred preparation.
func (s *Server) runProviderProcess(launch providers.LaunchConfig, run func(providers.LaunchConfig) error) error {
	f, declared := s.providerCredentials[launch.Provider]
	if !declared {
		return run(launch)
	}
	owner, err := f.owner()
	if err != nil {
		return errCredentialDenied
	}
	expected, err := owner.CredentialPresence()
	if err != nil {
		return errCredentialDenied
	}
	config, err := s.store.LoadDaemonConfigChecked()
	if err != nil {
		return errCredentialDenied
	}
	resolved, err := selectProvider(f.id, config)
	if err != nil || !reflect.DeepEqual(resolved.Config(), launch.ProviderConfig) {
		return errCredentialDenied
	}
	if launch.Env == nil {
		launch.Env = s.providerLaunchConfig(f.id, launch.ProviderConfig, launch.Cwd).Env
	}
	return f.applyToLaunch(owner, expected, launch, run)
}

// Registration happens before the first request. Only the scripted ACP
// adapter declares a setting. No config or client field can opt a provider in.
func (s *Server) declareProviderCredential(id, base, env string, required bool, argv []string) {
	if s.providerCredentials == nil {
		s.providerCredentials = make(map[string]providerCredential)
	}
	s.providerCredentials[id] = providerCredential{server: s, id: id, base: base, env: env, required: required, argv: slices.Clone(argv), invalidate: s.invalidateProviderObservations}
}

// Keep the saved row addressable while the fresh observation is pending.
// A peer can pull this snapshot between a write and the targeted probe.
func (s *Server) invalidateProviderObservations(id string) {
	var fallback *providerCatalog
	if cfg, err := s.store.LoadDaemonConfigChecked(); err == nil {
		fallback = s.buildCatalog(cfg, nil)
	}
	s.installations.Invalidate(id)
	s.catalogCacheWriteMu.Lock()
	defer s.catalogCacheWriteMu.Unlock()
	s.providerCatalogPublishMu.Lock()
	defer s.providerCatalogPublishMu.Unlock()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if s.providerCatalogEntryFloor == nil {
		s.providerCatalogEntryFloor = map[string]uint64{}
	}
	s.providerCatalogEntryFloor[id] = s.providerCatalogSeq
	for key, prior := range s.providerCatalogs {
		if prior == nil {
			continue
		}
		entries := slices.DeleteFunc(slices.Clone(prior.entries), func(e map[string]any) bool { return e["provider"] == id })
		metadata := maps.Clone(prior.metadataModeProviders)
		delete(metadata, id)
		updated := providerCatalogFromEntries(entries, prior.generatedAt, metadata)
		if fallback != nil {
			updated = mergeProviderCatalogEntries(updated, fallback, []string{id})
		}
		updated.gooseFingerprint = prior.gooseFingerprint
		updated.baseConfigIdentity = prior.baseConfigIdentity
		s.providerCatalogs[key] = updated
	}
}

func (s *Server) startCheckedProviderSession(launch providers.LaunchConfig, start func(providers.LaunchConfig) (providers.ManagedSession, error)) (providers.ManagedSession, error) {
	var sess providers.ManagedSession
	err := s.runProviderProcess(launch, func(checked providers.LaunchConfig) error {
		var startErr error
		if err := s.prepareCodexLaunch(&checked); err != nil {
			return errCredentialDenied
		}
		sess, startErr = start(checked)
		if startErr != nil && checked.CodexSource == "api_key" {
			return errCredentialDenied
		}
		return startErr
	})
	return sess, err
}
