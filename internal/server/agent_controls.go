package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Settings share the replacement lane so a native acknowledgement cannot race
// another setting, archive, restart, or provider switch. Recheck the generation
// after acquiring the lane: loading may have completed just before a replacement.
func (s *Server) beginAgentControl(agentID string) (*managedPi, func(), error) {
	mp, err := s.ensureAgentLoaded(agentID)
	if err != nil {
		return nil, func() {}, err
	}
	release := s.beginLifecycleMutation(agentID)
	if err := s.checkAgentControl(mp); err != nil {
		return nil, release, err
	}
	return mp, release, nil
}

func (s *Server) checkAgentControl(mp *managedPi) error {
	id := mp.recordSnapshot().ID
	s.mu.Lock()
	current := !s.closing && s.agents[id] == mp && !mp.closing.Load()
	s.mu.Unlock()
	if !current {
		return fmt.Errorf("agent session changed while applying settings: %s", id)
	}
	rec, err := s.store.GetAgent(id)
	if err != nil {
		return err
	}
	if rec == nil || rec.ArchivedAt != nil {
		return fmt.Errorf("agent is no longer active: %s", id)
	}
	return nil
}

func normalizedControl(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (s *Server) applyModelControl(ctx context.Context, mp *managedPi, value *string) (*string, bool, error) {
	value = normalizedControl(value)
	model := ""
	if value != nil {
		model = *value
	}
	rec := mp.recordSnapshot()
	provider, nativeModel, err := s.resolveAgentModel(rec, model)
	if err != nil {
		return nil, false, err
	}
	selected, err := mp.session.SetModel(ctx, provider, nativeModel)
	if err != nil && selected == nil {
		return nil, false, err
	}
	if value != nil && selected != nil {
		effective := selected.ID
		spec := providers.ResolveProviderSpecWithConfig(rec.Provider, s.providerConfigFor(rec.Provider))
		if spec.Protocol == "pi-rpc" || spec.Protocol == "omp-rpc" || spec.Protocol == "opencode-http" || spec.Protocol == "msp" ||
			(spec.Protocol == "codex-rpc" && (selected.Provider == "openai" || selected.Provider == "magpie")) {
			effective = selected.Provider + "/" + selected.ID
		}
		value = &effective
	}
	return value, true, err
}

// OpenCode acknowledges a model/variant pair, just as ACP acknowledges negotiated
// selections. Keep its compound persisted ID while leaving adapter wire IDs native.
func (s *Server) agentControlState(ctx context.Context, mp *managedPi) (*sdk.SessionState, error) {
	rec := mp.recordSnapshot()
	spec := providers.ResolveProviderSpecWithConfig(rec.Provider, s.providerConfigFor(rec.Provider))
	if spec.Protocol != "opencode-http" {
		return acpSelectionState(ctx, mp.session)
	}
	state, err := mp.session.GetState(ctx)
	if err != nil || state == nil {
		return state, err
	}
	if state.Model != nil && state.Model.Provider != "" {
		model := *state.Model
		model.ID = model.Provider + "/" + model.ID
		copy := *state
		copy.Model = &model
		state = &copy
	}
	return state, nil
}

type agentOptionApplier interface {
	ApplyOptions(context.Context, map[string]any) error
}

func applyFeatureControl(ctx context.Context, mp *managedPi, values map[string]any) error {
	if setter, ok := mp.session.(providers.FeatureValueApplier); ok {
		return setter.ApplyFeatureValues(ctx, values)
	}
	if setter, ok := mp.session.(agentOptionApplier); ok {
		for key := range values {
			if key != "auto_accept" {
				return fmt.Errorf("%s cannot change feature %q live", mp.recordSnapshot().Provider, key)
			}
		}
		return setter.ApplyOptions(ctx, values)
	}
	if setter, ok := mp.session.(providers.FeatureValueSetter); ok {
		setter.SetFeatureValues(values)
		return nil
	}
	return fmt.Errorf("%w: %s reads its feature toggles at launch", providers.ErrSettingNeedsRestart, mp.recordSnapshot().Provider)
}

// Persist explicit acknowledgements and safety downgrades, never inherited runtime defaults.
// Existing raw feature preferences can be canonicalized against the native accepted view.
func applyEffectiveFeatures(rec *store.AgentRecord, session providers.ManagedSession) {
	source, ok := session.(interface {
		EffectiveFeatureValues() map[string]any
		FeaturePreferenceUpdates() map[string]any
	})
	if !ok {
		return
	}
	if rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
	effective := source.EffectiveFeatureValues()
	updates := source.FeaturePreferenceUpdates()
	features := make(map[string]any, len(rec.Config.FeatureValues))
	for key, value := range rec.Config.FeatureValues {
		features[key] = value
	}
	for key := range features {
		canonical := key
		if key == "fast_mode" {
			canonical = "service_tier"
			delete(features, key)
		}
		if value, exists := effective[canonical]; exists {
			features[canonical] = value
		}
	}
	options := make(map[string]any, len(rec.Config.ProviderOptions))
	for key, value := range rec.Config.ProviderOptions {
		options[key] = value
	}
	for key, value := range updates {
		_, optionOwns := options[key]
		if key == "service_tier" {
			if _, legacy := options["fast_mode"]; legacy {
				optionOwns = true
				delete(options, "fast_mode")
			}
			delete(features, "fast_mode")
		}
		if optionOwns {
			options[key] = value
		}
		features[key] = value
	}
	if len(features) > 0 {
		rec.Config.FeatureValues = features
	}
	if len(options) > 0 {
		rec.Config.ProviderOptions = options
	}
}
