package server

import (
	"context"
	"fmt"
	"reflect"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// A queued switch may reach a provider already selected by an earlier turn.
// Apply its captured controls rather than switching again or dropping them.
func (s *Server) applyQueuedSwitchSettings(ctx context.Context, mp *managedPi, choice providerSwitchSelection) error {
	rec := mp.recordSnapshot()
	launch := createAgentConfig{Cwd: rec.Cwd, ProviderOptions: choice.ProviderOptions}
	if err := s.prepareAgentLaunch(ctx, &launch, "", &choice.launchSelection, rec.Cwd, rec.WorkspaceID, ""); err != nil {
		return err
	}
	if choice.ProviderOptions != nil && !reflect.DeepEqual(choice.ProviderOptions, providerOptionsOf(rec)) {
		return fmt.Errorf("provider launch options changed; reload the agent before retrying")
	}
	if choice.Model != nil && *choice.Model != "" {
		provider, model, err := s.resolveAgentModel(rec, *choice.Model)
		if err != nil {
			return err
		}
		if _, err = mp.session.SetModel(ctx, provider, model); err != nil {
			return err
		}
	}
	if choice.ModeID != nil && *choice.ModeID != "" {
		setter, ok := mp.session.(providers.ModeSetter)
		if !ok {
			return fmt.Errorf("provider cannot change mode in this session")
		}
		if err := setter.SetMode(ctx, *choice.ModeID); err != nil {
			return err
		}
	}
	if choice.ThinkingOptionID != nil && *choice.ThinkingOptionID != "" {
		if err := mp.session.SetThinkingLevel(ctx, *choice.ThinkingOptionID); err != nil {
			return err
		}
	}
	if len(choice.FeatureValues) > 0 {
		setter, ok := mp.session.(providers.FeatureValueSetter)
		if !ok {
			return fmt.Errorf("provider cannot change features in this session")
		}
		setter.SetFeatureValues(choice.FeatureValues)
	}
	state, err := acpSelectionState(ctx, mp.session)
	if err != nil {
		return err
	}
	rec = mp.mutateRecord(func(rec *store.AgentRecord) {
		if rec.Config == nil {
			rec.Config = &store.AgentConfig{}
		}
		if choice.Model != nil {
			rec.Config.Model = choice.Model
		}
		if choice.ModeID != nil {
			rec.Config.ModeID = choice.ModeID
			rec.LastModeID = choice.ModeID
		}
		if choice.ThinkingOptionID != nil {
			rec.Config.ThinkingOptionID = choice.ThinkingOptionID
		}
		if choice.FeatureValues != nil {
			rec.Config.FeatureValues = choice.FeatureValues
		}
		applyACPSelection(rec, state)
	})
	if err = s.store.UpsertAgent(rec); err != nil {
		return err
	}
	s.broadcastAgentUpdate(rec)
	return nil
}
