package server

import (
	"fmt"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// switchAgentHarness points an agent at another provider and stops its runtime, so the next message
// launches the new harness.
func (s *Server) switchAgentHarness(rec *store.AgentRecord, provider string) error {
	if rec == nil || rec.Provider == provider {
		return nil
	}
	// The lifecycle gate waits for an idle collection that is already closing this runtime and keeps
	// a new one away: a sweep that interleaved would write its own record, with the old provider and
	// its persistence handle, over the switch. The session is closed outside the server mutex.
	release := s.beginLifecycleMutation(rec.ID)
	defer release()
	s.mu.Lock()
	mp := s.agents[rec.ID]
	s.mu.Unlock()
	if mp != nil {
		mp.chiefDispatchMu.Lock()
		defer mp.chiefDispatchMu.Unlock()
	}
	if err := s.resetChiefArchivePosition(*rec); err != nil {
		return fmt.Errorf("reset Chief archive position before provider switch: %w", err)
	}
	next := rec.Clone()
	next.Provider = provider
	next.Persistence = nil
	next.RuntimeInfo = nil
	if err := s.store.UpsertAgent(next); err != nil {
		return fmt.Errorf("save provider switch: %w", err)
	}
	*rec = next
	s.mu.Lock()
	retired := s.agentRuntime.take(rec.ID)
	s.mu.Unlock()
	if retired != nil && retired.session != nil {
		_ = retired.closeSession()
	}
	s.revokeAgentMCPTokenQuietly(rec.ID)
	s.revokeAgentCredentialQuietly(rec.ID)
	s.broadcastAgentUpdate(*rec)
	return nil
}

func (s *Server) resetChiefArchivePosition(rec store.AgentRecord) error {
	if s.chief == nil || !agentlabels.IsChiefSession(rec.Labels) {
		return nil
	}
	if err := chief.ResetArchivePosition(s.chief.workspaceDir(), rec.ID); err != nil {
		return err
	}
	return chief.ResetCheckpointDelivery(s.chief.workspaceDir(), rec.ID)
}
