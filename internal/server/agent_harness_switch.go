package server

import "github.com/ByteTrue/byspace/internal/store"

// switchAgentHarness points an agent at another provider and stops its runtime, so the next message
// launches the new harness.
func (s *Server) switchAgentHarness(rec *store.AgentRecord, provider string) {
	if rec == nil || rec.Provider == provider {
		return
	}
	// The lifecycle gate waits for an idle collection that is already closing this runtime and keeps
	// a new one away: a sweep that interleaved would write its own record, with the old provider and
	// its persistence handle, over the switch. The session is closed outside the server mutex.
	release := s.beginLifecycleMutation(rec.ID)
	defer release()
	rec.Provider = provider
	rec.Persistence = nil
	rec.RuntimeInfo = nil
	_ = s.store.UpsertAgent(*rec)
	s.mu.Lock()
	mp := s.agents[rec.ID]
	delete(s.agents, rec.ID)
	s.mu.Unlock()
	if mp != nil && mp.session != nil {
		_ = mp.closeSession()
	}
	s.broadcastAgentUpdate(*rec)
}
