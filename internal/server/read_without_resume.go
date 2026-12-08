package server

import (
	"fmt"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/store"
)

// Read-only requests answer from what the daemon already holds or from what the agent left on
// disk. Resuming a collected runtime to answer them would spend a provider process on the mere act
// of opening an agent, so a read never starts one.

// runtimeForRead returns the agent's runtime when one is loaded, and nil when it is not. A
// collection that is closing the runtime is waited out first: reading through a runtime that is on
// its way out would answer from a session that is being torn down.
func (s *Server) runtimeForRead(agentID string) *managedPi {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waitForIdleCollectionLocked(agentID)
	return s.agents[agentID]
}

// recordForRead returns the stored record a read-only request answers from, or the reason the
// agent cannot be resumed at all — an unknown or archived agent still says why.
func (s *Server) recordForRead(agentID string) (*store.AgentRecord, error) {
	rec, err := s.store.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("agent not found: %s", agentID)
	}
	if rec.ArchivedAt != nil {
		return nil, fmt.Errorf("agent is archived: %s", agentID)
	}
	return rec, nil
}

// historyOnDisk reads what a collected agent left in its session file. Only Pi writes a transcript
// a read can parse without a process; another provider, and a session file that cannot be read,
// has no history to serve.
func historyOnDisk(rec store.AgentRecord) ([]pi.TimelineEntry, bool) {
	if !recordIsPiBacked(rec) {
		return nil, false
	}
	handle := nativeSessionHandle(rec)
	if handle == "" {
		return nil, false
	}
	rows, err := pi.LoadTimelineFromJSONL(handle)
	if err != nil {
		return nil, false
	}
	return rows, true
}

// historyRead is everything a read-only request about an agent's past answers from: the rows, the
// record they belong to, and where the next live event would land.
type historyRead struct {
	record store.AgentRecord
	rows   []pi.TimelineEntry
	// nextSeq is where the next live event lands; zero when nothing is known about it.
	nextSeq int
	// readable is false when a collected agent's history cannot be read from disk at all.
	readable bool
}

// historyForRead collects what a read-only request answers from, never starting a provider: the
// loaded runtime when there is one, the session file on disk when the runtime was collected.
func (s *Server) historyForRead(agentID string) (historyRead, error) {
	if mp := s.runtimeForRead(agentID); mp != nil {
		rows := mp.session.Timeline()
		return historyRead{record: mp.record, rows: rows, nextSeq: mp.session.StreamSeq() + 1, readable: true}, nil
	}
	rec, err := s.recordForRead(agentID)
	if err != nil {
		return historyRead{}, err
	}
	rows, ok := historyOnDisk(*rec)
	read := historyRead{record: *rec, rows: rows, readable: ok}
	// A collected agent has no live event stream to place the next sequence in, so a history with
	// no rows reports an empty window instead of a position nothing will ever use.
	if len(rows) > 0 {
		read.nextSeq = timelineSeqEndOf(rows[len(rows)-1]) + 1
	}
	return read, nil
}
