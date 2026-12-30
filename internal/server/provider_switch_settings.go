package server

import (
	"context"
	"errors"
	"fmt"
	"reflect"
)

// Direct requests retain their original dispatch grant. A background queue
// worker instead needs both the durable claim and the sender's current scope.
// Check outside the server and projection locks, immediately before provider I/O.
func (s *Server) checkProviderControlAccess(ctx context.Context, mp *managedAgent, queued *queueAttempt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.requestAccessCurrent(ctx) {
		return errors.New("provider control access changed")
	}
	if queued == nil {
		return nil
	}
	rec := mp.recordSnapshot()
	q, err := s.store.ReadAgentQueue(rec.ID)
	if err != nil {
		return err
	}
	if len(q.Items) == 0 || q.Items[0].Seq != queued.seq || q.Items[0].Attempt != s.epoch ||
		q.Items[0].Revoked || !s.queueSenderAllowed(queued.sender, &rec) {
		return errors.New("queue authority changed")
	}
	return ctx.Err()
}

// A queued switch may reach a provider already selected by an earlier turn.
// Reuse the live control acknowledgements under the existing lifecycle reservation.
func (s *Server) applyQueuedSwitchSettings(ctx context.Context, mp *managedAgent, choice providerSwitchSelection, caller string, queued *queueAttempt) error {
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
	}, queued)
}
