package server

import (
	"context"
	"errors"
	"maps"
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
	launch := f.server.providerLaunchConfig(f.id, resolved.Config(), cwd)
	_, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil || len(f.argv) == 0 || f.argv[0] != command || !slices.Equal(f.argv, argv) {
		return errCredentialDenied
	}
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
