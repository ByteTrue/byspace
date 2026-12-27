package server

import (
	"context"
	"fmt"
	"reflect"
)

// A queued switch may reach a provider already selected by an earlier turn.
// Reuse the live control acknowledgements under the existing lifecycle reservation.
func (s *Server) applyQueuedSwitchSettings(ctx context.Context, mp *managedAgent, choice providerSwitchSelection, caller string) error {
	rec := mp.recordSnapshot()
	launch := createAgentConfig{Cwd: rec.Cwd}
	if err := s.prepareAgentLaunch(ctx, &launch, "", &choice.launchSelection, rec.Cwd, rec.WorkspaceID, caller); err != nil {
		return err
	}
	if choice.ProviderOptions != nil && !reflect.DeepEqual(choice.ProviderOptions, providerOptionsOf(rec)) {
		return fmt.Errorf("provider launch options changed; reload the agent before retrying")
	}
	return s.applyAgentControls(ctx, mp, agentControlConfig{
		ModelID: launch.Model, ModelRequested: choice.Model != nil,
		ThinkingOptionID: launch.ThinkingOptionID, ThinkingRequested: choice.ThinkingOptionID != nil,
		ModeID: launch.ModeID, FeatureValues: launch.FeatureValues,
	})
}
