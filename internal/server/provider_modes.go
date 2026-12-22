package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	agentmode "github.com/ByteTrue/byspace/internal/agent/mode"
	"github.com/ByteTrue/byspace/internal/agent/providers"
)

var errModeInventoryUnknown = errors.New("mode inventory is not available")

// modeCatalogError is a failure retained by one scoped catalog probe. Intentional
// listings and launches may retry it so a transient startup failure does not stick.
type modeCatalogError struct{ message string }

func (e *modeCatalogError) Error() string { return e.message }

// Mode reads never discover providers. A live session owns its negotiated inventory;
// otherwise dynamic modes belong to exactly one cached checkout, including the host scope.
func (s *Server) providerModes(provider, cwd string, session providers.ManagedSession) ([]providers.ModeDefinition, error) {
	return s.providerModesForConfig(provider, cwd, session, s.providerConfigFor(provider))
}

// The session launch supplies its captured configuration; ordinary reads use the current one.
func (s *Server) providerModesForConfig(provider, cwd string, session providers.ManagedSession, config map[string]any) ([]providers.ModeDefinition, error) {
	if !providers.IsKnownProvider(provider) && config == nil {
		return nil, fmt.Errorf("unknown provider %q", provider)
	}
	spec, _, err := providers.ProviderSpecForLaunch(provider, config)
	if err != nil {
		return nil, err
	}
	if !providers.HasDynamicModes(spec) {
		return spec.Modes, nil
	}
	if reporter, ok := session.(providers.ModeReporter); ok {
		return providers.DecorateModes(reporter.AvailableModes(), spec.Modes), nil
	}
	catalog := s.cachedProviderCatalog(cwd)
	if catalog == nil {
		return nil, errModeInventoryUnknown
	}
	for _, entry := range catalog.entries {
		if entry["provider"] != provider {
			continue
		}
		if message, ok := entry["error"].(string); ok && message != "" {
			return nil, &modeCatalogError{message: message}
		}
		if entry["status"] != "ready" {
			return nil, &modeCatalogError{message: fmt.Sprintf("provider %q is unavailable", provider)}
		}
		if catalog.metadataModeProviders[provider] {
			return nil, errModeInventoryUnknown
		}
		raw, ok := entry["modes"]
		if !ok {
			return nil, errModeInventoryUnknown
		}
		modes, err := decodeCatalogModes(raw)
		if err != nil {
			return nil, err
		}
		return providers.DecorateModes(modes, spec.Modes), nil
	}
	return nil, errModeInventoryUnknown
}

// Typed catalog entries keep observation flags that JSON tags intentionally keep off the wire.
func decodeCatalogModes(raw any) ([]providers.ModeDefinition, error) {
	if typed, ok := raw.([]providers.ModeDefinition); ok {
		if typed == nil {
			return []providers.ModeDefinition{}, nil
		}
		return append([]providers.ModeDefinition{}, typed...), nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	modes := []providers.ModeDefinition{}
	if err := json.Unmarshal(encoded, &modes); err != nil {
		return nil, err
	}
	if modes == nil {
		modes = []providers.ModeDefinition{}
	}
	return modes, nil
}

// Only an intentional mode listing or launch may request discovery, and only for its provider.
func (s *Server) readyProviderModes(ctx context.Context, provider, cwd string) ([]providers.ModeDefinition, error) {
	modes, err := s.providerModes(provider, cwd, nil)
	if err == nil {
		return modes, nil
	}
	var catalogErr *modeCatalogError
	if !errors.Is(err, errModeInventoryUnknown) && !errors.As(err, &catalogErr) {
		return nil, err
	}
	s.rebuildProviderCatalogFor(ctx, s.store.LoadDaemonConfig(), cwd, []string{provider})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.providerModes(provider, cwd, nil)
}

func (s *Server) resolveAgentMode(ctx context.Context, provider, cwd string, requested, callerID *string, unattended bool) (*string, error) {
	// No mode was requested, no caller's mode can be inherited, and no unattended
	// default is sought: the provider's default mode needs no mode discovery. This
	// keeps create and launch validation from probing a dynamic catalog they do not
	// consult; explicit modes, inheritance, profiles, and unattended schedules still
	// resolve against the scoped inventory below.
	if requested == nil && callerID == nil && !unattended {
		return nil, nil
	}
	modes, err := s.readyProviderModes(ctx, provider, cwd)
	if err != nil {
		return nil, err
	}
	var parentModes []providers.ModeDefinition
	availableModes := make([]string, 0, len(modes))
	if len(modes) == 0 {
		// A static provider that declares no modes keeps the legacy pass-through:
		// nil means "unknown", unlike a dynamic provider whose observed inventory
		// is genuinely empty.
		if spec, _, specErr := providers.ProviderSpecForLaunch(provider, s.providerConfigFor(provider)); specErr == nil && !providers.HasDynamicModes(spec) {
			availableModes = nil
		}
	}
	input := agentmode.Input{Provider: provider, Requested: requested, Unattended: unattended, AvailableModes: availableModes}
	if callerID != nil {
		record, err := s.store.GetAgent(*callerID)
		if err != nil {
			return nil, err
		}
		if record == nil {
			return nil, fmt.Errorf("unknown caller agent %q", *callerID)
		}
		parent := &agentmode.Parent{Provider: record.Provider}
		if record.Config != nil {
			parent.ModeID = record.Config.ModeID
		}
		// Never probe a caller while deciding whether it may inherit unattended authority.
		var parentSession providers.ManagedSession
		s.mu.Lock()
		if current := s.agents[record.ID]; current != nil {
			parentSession = current.session
		}
		s.mu.Unlock()
		parentModes, _ = s.providerModes(record.Provider, record.Cwd, parentSession)
		parent.Unattended = modeIsUnattended(parentModes, parent.ModeID)
		input.Parent = parent
	}
	for _, mode := range modes {
		input.AvailableModes = append(input.AvailableModes, mode.ID)
		if mode.IsUnattended && input.TargetUnattendedMode == nil {
			id := mode.ID
			input.TargetUnattendedMode = &id
		}
	}
	resolved, err := agentmode.Resolve(input)
	if err != nil {
		return nil, err
	}
	// An agent may not acquire unattended authority by selecting an operator's profile.
	// This does not change the grants enforced by the request authorization boundary.
	if input.Parent != nil && !input.Parent.Unattended && resolved != nil {
		if modeIsUnattended(modes, resolved) {
			return nil, fmt.Errorf("constrained agent caller cannot select unattended mode for provider %q", provider)
		}
		parent := input.Parent
		sameMode := parent.Provider == provider && parent.ModeID != nil && *parent.ModeID == *resolved
		if !sameMode {
			parentRank, targetRank := modeRank(parentModes, parent.ModeID), modeRank(modes, resolved)
			if parentRank == 0 || targetRank == 0 || targetRank > parentRank {
				return nil, fmt.Errorf("constrained agent caller cannot select more permissive or unclassified mode %q for provider %q", *resolved, provider)
			}
		}
	}
	return resolved, nil
}

func modeRank(modes []providers.ModeDefinition, id *string) int {
	if id == nil {
		return 0
	}
	for _, mode := range modes {
		if mode.ID != *id {
			continue
		}
		tier := mode.PermissionTier
		if tier == "" {
			tier = mode.ColorTier
		}
		switch tier {
		case "planning":
			return 1
		case "safe":
			return 2
		case "moderate":
			return 3
		case "dangerous":
			return 4
		}
	}
	return 0
}

func modeIsUnattended(modes []providers.ModeDefinition, id *string) bool {
	if id == nil {
		return false
	}
	for _, mode := range modes {
		if mode.ID == *id {
			return mode.IsUnattended
		}
	}
	return false
}
