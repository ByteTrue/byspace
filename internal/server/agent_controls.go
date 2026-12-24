package server

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Settings share the replacement lane so a native acknowledgement cannot race
// another setting, archive, restart, or provider switch. Recheck the generation
// after acquiring the lane: loading may have completed just before a replacement.
func (s *Server) beginAgentControl(agentID, expectedProvider string) (*managedPi, func(), error) {
	mp, err := s.ensureAgentLoaded(agentID)
	if err != nil {
		return nil, func() {}, err
	}
	release := s.beginLifecycleMutation(agentID)
	if err := s.checkAgentControl(mp); err != nil {
		return nil, release, err
	}
	if expectedProvider != "" && mp.recordSnapshot().Provider != expectedProvider {
		return nil, release, fmt.Errorf("agent provider changed before applying settings")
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

// A restored session can canonicalize explicit feature preferences against the
// running provider. Persist only those fields, only after the native identity
// check, and only while the durable record still names the same provider,
// native session, and feature fields preparation started from. New agents and
// provider switches/imports commit their prepared record at their own boundary.
func (s *Server) persistPreparedFeaturePreferences(before, prepared store.AgentRecord) (store.AgentRecord, error) {
	var beforeValues, beforeOptions, preparedValues, preparedOptions map[string]any
	if before.Config != nil {
		beforeValues = before.Config.FeatureValues
		beforeOptions = before.Config.ProviderOptions
	}
	if prepared.Config != nil {
		preparedValues = prepared.Config.FeatureValues
		preparedOptions = prepared.Config.ProviderOptions
	}
	if reflect.DeepEqual(beforeValues, preparedValues) && reflect.DeepEqual(beforeOptions, preparedOptions) {
		return prepared, nil
	}
	provider := prepared.Provider
	saved, updated, err := s.store.UpdateAgent(prepared.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != provider || rec.ArchivedAt != nil || !samePersistenceIdentity(rec.Persistence, before.Persistence) {
			return false
		}
		var currentValues, currentOptions map[string]any
		if rec.Config != nil {
			currentValues = rec.Config.FeatureValues
			currentOptions = rec.Config.ProviderOptions
		}
		if !reflect.DeepEqual(currentValues, beforeValues) || !reflect.DeepEqual(currentOptions, beforeOptions) {
			return false
		}
		candidate := prepared.Clone()
		if candidate.Config != nil && rec.Config == nil {
			rec.Config = &store.AgentConfig{}
		}
		if rec.Config != nil {
			if candidate.Config != nil {
				rec.Config.FeatureValues = candidate.Config.FeatureValues
				rec.Config.ProviderOptions = candidate.Config.ProviderOptions
			} else {
				rec.Config.FeatureValues = nil
				rec.Config.ProviderOptions = nil
			}
		}
		return true
	})
	if err != nil {
		return prepared, err
	}
	if saved == nil {
		return prepared, errors.New("agent no longer exists")
	}
	if !updated {
		return prepared, errors.New("agent changed before saving prepared feature preferences")
	}
	live := saved.Clone()
	if prepared.Config != nil {
		if live.Config == nil {
			live.Config = &store.AgentConfig{}
		}
		if before.Config == nil || !reflect.DeepEqual(before.Config.Model, prepared.Config.Model) {
			live.Config.Model = prepared.Config.Model
		}
		if before.Config == nil || !reflect.DeepEqual(before.Config.ModeID, prepared.Config.ModeID) {
			live.Config.ModeID = prepared.Config.ModeID
		}
		if before.Config == nil || !reflect.DeepEqual(before.Config.ThinkingOptionID, prepared.Config.ThinkingOptionID) {
			live.Config.ThinkingOptionID = prepared.Config.ThinkingOptionID
		}
	}
	if !reflect.DeepEqual(before.RuntimeInfo, prepared.RuntimeInfo) {
		live.RuntimeInfo = prepared.RuntimeInfo
	}
	if !reflect.DeepEqual(before.Title, prepared.Title) {
		live.Title = prepared.Title
	}
	if before.LastActivityAt != prepared.LastActivityAt {
		live.LastActivityAt = prepared.LastActivityAt
	}
	if !reflect.DeepEqual(before.ProviderHistory, prepared.ProviderHistory) {
		live.ProviderHistory = prepared.ProviderHistory
	}
	live.CapabilitySnapshot = prepared.CapabilitySnapshot
	return live, nil
}

type agentControlConfig struct {
	ModelID           *string        `json:"modelId"`
	ModeID            *string        `json:"modeId"`
	ThinkingOptionID  *string        `json:"thinkingOptionId"`
	FeatureValues     map[string]any `json:"featureValues"`
	ModelRequested    bool           `json:"-"`
	ThinkingRequested bool           `json:"-"`
}

// applyAgentControls runs under the caller's lifecycle reservation. Both live
// settings and a queued turn keep the acknowledged prefix on partial failure.
func (s *Server) applyAgentControls(ctx context.Context, mp *managedPi, config agentControlConfig) error {
	if err := s.checkAgentControl(mp); err != nil {
		return err
	}
	// Preserve each acknowledged step even if a later step in the bundle fails.
	var applyErr error
	var modelApplied, thinkingApplied, modeApplied, featuresApplied bool
	if config.ModelRequested {
		var selectedModel *string
		selectedModel, modelApplied, applyErr = s.applyModelControl(ctx, mp, config.ModelID)
		if modelApplied {
			config.ModelID = selectedModel
		}
	}
	if applyErr == nil && config.ThinkingRequested {
		config.ThinkingOptionID = normalizedControl(config.ThinkingOptionID)
		level := ""
		if config.ThinkingOptionID != nil {
			level = *config.ThinkingOptionID
		}
		if err := mp.session.SetThinkingLevel(ctx, level); err != nil {
			applyErr = err
		} else {
			thinkingApplied = true
		}
	}
	spec := providers.ResolveProviderSpecWithConfig(mp.recordSnapshot().Provider, s.providerConfigFor(mp.recordSnapshot().Provider))
	if applyErr == nil && config.ModeID != nil && (strings.TrimSpace(*config.ModeID) != "" || spec.Protocol == "claude-stream") {
		if setter, ok := mp.session.(providers.ModeSetter); ok {
			if err := setter.SetMode(ctx, *config.ModeID); err != nil {
				applyErr = err
			} else {
				modeApplied = true
			}
		} else if applyErr == nil {
			applyErr = fmt.Errorf("%s reads its mode at launch; restart the agent to change it", mp.recordSnapshot().Provider)
		}
	}
	featureValues := config.FeatureValues
	if applyErr == nil && len(featureValues) > 0 {
		applyErr = applyFeatureControl(ctx, mp, featureValues)
		featuresApplied = applyErr == nil
	}

	selectedState, selectionErr := s.agentControlState(ctx, mp)
	if applyErr == nil {
		applyErr = selectionErr
	}
	if !modelApplied && !thinkingApplied && !modeApplied && !featuresApplied {
		if applyErr != nil {
			s.syncACPSelection(ctx, mp)
		}
		return applyErr
	}

	if ownershipErr := s.checkAgentControl(mp); ownershipErr != nil {
		return ownershipErr
	}

	apply := func(rec *store.AgentRecord) {
		if rec.Config == nil {
			rec.Config = &store.AgentConfig{}
		}
		if modelApplied {
			rec.Config.Model = config.ModelID
		}
		if modeApplied {
			rec.Config.ModeID = config.ModeID
			rec.LastModeID = config.ModeID
		}
		if thinkingApplied {
			rec.Config.ThinkingOptionID = config.ThinkingOptionID
		}
		applyACPSelection(rec, selectedState)
		if modeApplied && selectedState != nil && selectedState.ModeID != "" {
			rec.LastModeID = &selectedState.ModeID
		}
		if modelApplied && config.ModelID == nil {
			rec.Config.Model = nil
		}
		if featuresApplied {
			if rec.Config.FeatureValues == nil {
				rec.Config.FeatureValues = map[string]any{}
			}
			for key, value := range featureValues {
				rec.Config.FeatureValues[key] = value
			}
		}
		applyEffectiveFeatures(rec, mp.session)
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	candidate := mp.recordSnapshot()
	apply(&candidate)
	provider := candidate.Provider
	saved, persisted, saveErr := s.store.UpdateAgent(candidate.ID, func(rec *store.AgentRecord) bool {
		if rec.Provider != provider || rec.ArchivedAt != nil {
			return false
		}
		rec.Config = candidate.Config
		rec.RuntimeInfo = candidate.RuntimeInfo
		rec.LastModeID = candidate.LastModeID
		rec.UpdatedAt = candidate.UpdatedAt
		return true
	})
	if saveErr != nil {
		return errors.Join(applyErr, saveErr)
	}
	if !persisted || saved == nil {
		return errors.Join(applyErr, errors.New("agent changed before saving settings"))
	}
	savedCopy := saved.Clone()
	s.mu.Lock()
	if s.agents[candidate.ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return errors.Join(applyErr, errors.New("agent session changed while applying settings"))
	}
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
		rec.Config = savedCopy.Config
		rec.RuntimeInfo = savedCopy.RuntimeInfo
		rec.LastModeID = savedCopy.LastModeID
		rec.UpdatedAt = savedCopy.UpdatedAt
	})
	s.mu.Unlock()
	// A bundle changes several fields at once; the composer and the picker both read them from the
	// agent snapshot, so the update has to be pushed rather than left to the response.
	s.broadcastAgentUpdate(recCopy)

	return applyErr
}
