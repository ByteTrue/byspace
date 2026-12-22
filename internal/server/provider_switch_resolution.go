package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

const handoffResolutionContinueWithoutResendingContext = "continue_without_resending_context"

type handoffResolutionRequest struct {
	RequestID         string `json:"requestId"`
	AgentID           string `json:"agentId"`
	ExpectedProvider  string `json:"expectedProvider"`
	ExpectedSessionID string `json:"expectedSessionId"`
	ExpectedAttemptID string `json:"expectedAttemptId"`
	Resolution        string `json:"resolution"`
}

// handoffPersistenceID is the durable native identity the operator saw when
// acknowledging an uncertain handoff. SessionID is canonical; a provider that
// only exposed a session file still records that handle as NativeHandle.
func handoffPersistenceID(rec store.AgentRecord) string {
	if rec.Persistence == nil {
		return ""
	}
	if id := strings.TrimSpace(rec.Persistence.SessionID); id != "" {
		return id
	}
	if handle, ok := rec.Persistence.NativeHandle.(string); ok {
		return strings.TrimSpace(handle)
	}
	return ""
}

func handoffRecordUncertain(rec store.AgentRecord) bool {
	return rec.ProviderHistory != nil && rec.ProviderHistory.ContextPending && rec.ProviderHistory.ContextAttemptID != ""
}

func handoffIdentityMatches(rec store.AgentRecord, req handoffResolutionRequest) bool {
	return rec.ID == req.AgentID &&
		rec.Provider == req.ExpectedProvider &&
		handoffPersistenceID(rec) == req.ExpectedSessionID &&
		rec.ProviderHistory != nil &&
		rec.ProviderHistory.ContextAttemptID == req.ExpectedAttemptID
}

func handoffRecordMatchesResolution(rec store.AgentRecord, req handoffResolutionRequest) bool {
	return handoffRecordUncertain(rec) && handoffIdentityMatches(rec, req)
}

func (s *Server) handleResolveHandoff(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var fields struct {
		RequestID         string `json:"requestId"`
		AgentID           string `json:"agentId"`
		ExpectedProvider  string `json:"expectedProvider"`
		ExpectedSessionID string `json:"expectedSessionId"`
		ExpectedAttemptID string `json:"expectedAttemptId"`
		Resolution        string `json:"resolution"`
	}
	err := json.Unmarshal(raw, &fields)
	req := handoffResolutionRequest{
		RequestID:         fields.RequestID,
		AgentID:           fields.AgentID,
		ExpectedProvider:  fields.ExpectedProvider,
		ExpectedSessionID: fields.ExpectedSessionID,
		ExpectedAttemptID: fields.ExpectedAttemptID,
		Resolution:        fields.Resolution,
	}
	if err == nil && !s.authorizationForSink(sink).AllowsInbound("agent.handoff.resolve.request") {
		err = errors.New("permission denied for agent.handoff.resolve.request")
	}
	if err == nil {
		actor, actorErr := s.verifiedChiefActor(sink, "", false)
		if actorErr != nil {
			err = actorErr
		} else if actor != "" {
			err = errors.New("handoff recovery requires an operator connection")
		}
	}
	if err == nil {
		err = s.resolveHandoff(req)
	}
	_ = sendSessionMsg(ctx, sink, "agent.handoff.resolve.response", map[string]any{
		"requestId": req.RequestID,
		"agentId":   req.AgentID,
		"accepted":  err == nil,
		"error":     errorText(err),
	})
}

func (s *Server) resolveHandoff(req handoffResolutionRequest) error {
	if req.Resolution != handoffResolutionContinueWithoutResendingContext ||
		req.AgentID == "" || req.ExpectedProvider == "" || req.ExpectedSessionID == "" || req.ExpectedAttemptID == "" {
		return errors.New("explicit confirmation and the current handoff identity are required")
	}
	defer s.beginLifecycleMutation(req.AgentID)()
	s.mu.Lock()
	mp := s.agents[req.AgentID]
	blocked := s.closing || s.agentLoads[req.AgentID] != nil
	if mp != nil {
		blocked = blocked || mp.closing.Load() || mp.admittedPrompts != 0 || mp.settlingTurns != 0 ||
			mp.transition.Load() != nil || mp.handoffInFlight
	}
	s.mu.Unlock()
	if blocked {
		return errors.New("agent runtime changed or is busy; review the current handoff before continuing")
	}
	if mp != nil && (mp.session.Status() == "running" || len(mp.session.PendingPermissions()) > 0) {
		return errors.New("wait for native work and permissions to settle before acknowledging the handoff")
	}
	s.mu.Lock()
	var runtimeRecord store.AgentRecord
	if mp != nil {
		runtimeRecord = mp.recordSnapshot()
	}
	if s.closing || s.agents[req.AgentID] != mp ||
		(mp != nil && (mp.closing.Load() || mp.admittedPrompts != 0 || mp.settlingTurns != 0 ||
			mp.transition.Load() != nil || mp.handoffInFlight || !handoffIdentityMatches(runtimeRecord, req) ||
			(mp.handoffPending != nil && mp.handoffPending.token != req.ExpectedAttemptID))) {
		s.mu.Unlock()
		return errors.New("handoff changed; review it again before confirming")
	}
	var result store.AgentRecord
	now := time.Now().UTC().Format(time.RFC3339Nano)
	saved, updated, err := s.store.UpdateAgent(req.AgentID, func(rec *store.AgentRecord) bool {
		if !handoffRecordMatchesResolution(*rec, req) {
			return false
		}
		if mp != nil {
			// Persist the live record so visible runtime history is not
			// replaced by an older disk snapshot.
			*rec = runtimeRecord
		}
		rec.ProviderHistory.ContextPending = false
		rec.ProviderHistory.ContextAttemptID = ""
		rec.UpdatedAt = now
		return true
	})
	if err == nil && !updated {
		err = errors.New("handoff changed; review it again before confirming")
	}
	if err == nil {
		if mp != nil {
			// Preserve runtime-owned visible history while clearing the durable
			// uncertainty marker; a late event cannot re-arm it.
			mp.mutateRecord(func(rec *store.AgentRecord) {
				rec.ProviderHistory.ContextPending = false
				rec.ProviderHistory.ContextAttemptID = ""
				rec.UpdatedAt = saved.UpdatedAt
			})
			mp.handoffPending = nil
			mp.settlingTurns++
			result = mp.recordSnapshot()
		} else {
			result = *saved
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if mp != nil {
		defer func() {
			s.mu.Lock()
			mp.settlingTurns--
			s.mu.Unlock()
		}()
	}
	s.broadcastAgentUpdate(result)
	return nil
}
