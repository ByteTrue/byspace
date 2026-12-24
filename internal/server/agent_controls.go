package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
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

// Read provider feature state before entering a store or server lock; the pure
// projection below must never call the provider while durable state is locked.
func effectiveFeatureSnapshot(session providers.ManagedSession) (map[string]any, map[string]any, bool) {
	source, ok := session.(interface {
		EffectiveFeatureValues() map[string]any
		FeaturePreferenceUpdates() map[string]any
	})
	if !ok {
		return nil, nil, false
	}
	return maps.Clone(source.EffectiveFeatureValues()), maps.Clone(source.FeaturePreferenceUpdates()), true
}

// Persist explicit acknowledgements and safety downgrades, never inherited runtime defaults.
// Existing raw feature preferences can be canonicalized against the native accepted view.
func applyEffectiveFeatureValues(rec *store.AgentRecord, effective, updates map[string]any) {
	if rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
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

func applyEffectiveFeatures(rec *store.AgentRecord, session providers.ManagedSession) {
	effective, updates, ok := effectiveFeatureSnapshot(session)
	if !ok {
		return
	}
	applyEffectiveFeatureValues(rec, effective, updates)
}

// agentControlProjection carries only the fields acknowledged by one control plus
// the negotiated session state. Applying it to a fresh record preserves concurrent
// option changes, manual/auto titles and newer activity timestamps.
type agentControlProjection struct {
	UpdatedAt         string
	Model             *string
	ModelApplied      bool
	ResetModel        bool
	ThinkingOptionID  *string
	ThinkingApplied   bool
	ModeID            *string
	ModeApplied       bool
	FeatureValues     map[string]any
	FeaturesApplied   bool
	State             *sdk.SessionState
	SyncFeatures      bool
	EffectiveFeatures map[string]any
	FeatureUpdates    map[string]any
}

func applyAgentControlProjection(rec *store.AgentRecord, projection agentControlProjection) {
	needsConfig := projection.ModelApplied || projection.ThinkingApplied || projection.ModeApplied || projection.FeaturesApplied || projection.State != nil || projection.SyncFeatures
	if needsConfig && rec.Config == nil {
		rec.Config = &store.AgentConfig{}
	}
	if rec.Config != nil {
		if projection.ThinkingApplied {
			rec.Config.ThinkingOptionID = cloneStringPtr(projection.ThinkingOptionID)
		}
		if projection.ModeApplied {
			rec.Config.ModeID = cloneStringPtr(projection.ModeID)
		}
		if projection.ModelApplied {
			rec.Config.Model = cloneStringPtr(projection.Model)
		}
		if projection.FeaturesApplied {
			if rec.Config.FeatureValues == nil {
				rec.Config.FeatureValues = map[string]any{}
			}
			for key, value := range projection.FeatureValues {
				rec.Config.FeatureValues[key] = value
			}
		}
	}
	if projection.State != nil {
		applyACPSelection(rec, projection.State)
	}
	if projection.ModelApplied && projection.ResetModel && rec.Config != nil {
		rec.Config.Model = nil
		if rec.RuntimeInfo != nil {
			rec.RuntimeInfo.Model = nil
		}
	}
	if projection.ModeApplied && rec.Config != nil {
		rec.LastModeID = cloneStringPtr(rec.Config.ModeID)
	}
	if projection.SyncFeatures {
		applyEffectiveFeatureValues(rec, projection.EffectiveFeatures, projection.FeatureUpdates)
	}
	if projection.UpdatedAt != "" {
		rec.UpdatedAt = projection.UpdatedAt
	}
}

// Same-provider replacements carry a new native Persistence handle. Allow only the
// first handle sync of the live session while a control is in flight.
func agentControlOwnsRecord(rec *store.AgentRecord, owner store.AgentRecord, state *sdk.SessionState) bool {
	if rec.Provider != owner.Provider || rec.ArchivedAt != nil {
		return false
	}
	if !samePersistenceIdentity(rec.Persistence, owner.Persistence) {
		switch {
		case owner.Persistence == nil:
			if rec.Persistence == nil || rec.Persistence.Provider != owner.Provider {
				return false
			}
			expectedSession := ""
			if state != nil {
				expectedSession = state.SessionID
			}
			if expectedSession == "" && owner.RuntimeInfo != nil && owner.RuntimeInfo.SessionID != nil {
				expectedSession = *owner.RuntimeInfo.SessionID
			}
			if expectedSession != "" {
				expected := &store.AgentPersistenceHandle{Provider: owner.Provider, SessionID: expectedSession, NativeHandle: expectedSession}
				if !samePersistenceIdentity(rec.Persistence, expected) {
					return false
				}
			}
		case rec.Persistence == nil || rec.Persistence.Provider != owner.Provider:
			return false
		case owner.Persistence.Provider != "" && owner.Persistence.Provider != owner.Provider:
			return false
		case rec.Persistence.SessionID != owner.Persistence.SessionID:
			return false
		case !reflect.DeepEqual(rec.Persistence.NativeHandle, owner.Persistence.NativeHandle):
			return false
		}
	}
	if state != nil && state.SessionID != "" && rec.RuntimeInfo != nil && rec.RuntimeInfo.SessionID != nil {
		if recorded := strings.TrimSpace(*rec.RuntimeInfo.SessionID); recorded != "" && recorded != state.SessionID {
			return false
		}
	}
	return true
}

func (s *Server) persistAgentControlProjection(mp *managedPi, owner store.AgentRecord, projection agentControlProjection, onlyIfChanged bool) (store.AgentRecord, bool, error) {
	var owned, unchanged bool
	saved, persisted, err := s.store.UpdateAgent(owner.ID, func(rec *store.AgentRecord) bool {
		if !agentControlOwnsRecord(rec, owner, projection.State) {
			return false
		}
		owned = true
		if !onlyIfChanged && rec.Config == nil && owner.Config != nil {
			seeded := owner.Clone()
			rec.Config = seeded.Config
		}
		if onlyIfChanged {
			applied := projection
			updatedAt := applied.UpdatedAt
			applied.UpdatedAt = ""
			before := rec.Clone()
			applyAgentControlProjection(rec, applied)
			if reflect.DeepEqual(before, *rec) {
				unchanged = true
				return false
			}
			if updatedAt != "" {
				rec.UpdatedAt = updatedAt
			}
			return true
		}
		applyAgentControlProjection(rec, projection)
		return true
	})
	if err != nil {
		return store.AgentRecord{}, false, err
	}
	if !persisted || saved == nil {
		if onlyIfChanged && owned && unchanged {
			return store.AgentRecord{}, false, nil
		}
		return store.AgentRecord{}, false, errors.New("agent changed before saving settings")
	}

	s.mu.Lock()
	if s.agents[owner.ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return store.AgentRecord{}, false, errors.New("agent session changed while applying settings")
	}
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) {
		applyAgentControlProjection(rec, projection)
	})
	s.mu.Unlock()
	return recCopy, true, nil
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
	owner := mp.recordSnapshot()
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

	projection := agentControlProjection{
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339Nano),
		Model:            config.ModelID,
		ModelApplied:     modelApplied,
		ResetModel:       modelApplied && config.ModelID == nil,
		ThinkingOptionID: config.ThinkingOptionID,
		ThinkingApplied:  thinkingApplied,
		ModeID:           config.ModeID,
		ModeApplied:      modeApplied,
		FeatureValues:    featureValues,
		FeaturesApplied:  featuresApplied,
		State:            selectedState,
	}
	projection.EffectiveFeatures, projection.FeatureUpdates, projection.SyncFeatures = effectiveFeatureSnapshot(mp.session)
	recCopy, _, saveErr := s.persistAgentControlProjection(mp, owner, projection, false)
	if saveErr != nil {
		return errors.Join(applyErr, saveErr)
	}
	// A bundle changes several fields at once; the composer and the picker both read them from the
	// agent snapshot, so the update has to be pushed rather than left to the response.
	s.broadcastAgentUpdate(recCopy)

	return applyErr
}
