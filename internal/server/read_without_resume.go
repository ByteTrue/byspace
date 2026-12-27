package server

import (
	"fmt"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Read-only requests answer from what the daemon already holds or from what the agent left on
// disk. Resuming a collected runtime to answer them would spend a provider process on the mere act
// of opening an agent, so a read never starts one.

// runtimeForRead returns the agent's runtime when one is loaded, and nil when it is not. A
// collection that is closing the runtime is waited out first: reading through a runtime that is on
// its way out would answer from a session that is being torn down.
func (s *Server) runtimeForRead(agentID string) *managedAgent {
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
func (s *Server) historyOnDisk(rec store.AgentRecord) ([]pi.TimelineEntry, bool) {
	if !s.recordIsPiBacked(rec) {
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

// readRuntime answers where a read-only request gets its answers from: the agent's runtime when
// one is loaded, or the stored record of an agent whose runtime was deliberately closed and must
// not be resumed for a read. An agent that is merely unloaded — because the daemon has not opened
// it since it started — is loaded the way it always was: its history may exist only in its
// provider, and a read that answered with nothing would look like the conversation was lost.
func (s *Server) readRuntime(agentID string) (*managedAgent, *store.AgentRecord, error) {
	if mp := s.runtimeForRead(agentID); mp != nil {
		return mp, nil, nil
	}
	rec, err := s.recordForRead(agentID)
	if err != nil {
		return nil, nil, err
	}
	if rec.LastStatus == "closed" {
		return nil, rec, nil
	}
	mp, err := s.ensureAgentLoaded(agentID)
	if err != nil {
		return nil, nil, err
	}
	return mp, nil, nil
}

func visibleUserTimelineItem(item sdk.TimelineItem) (sdk.TimelineItem, bool) {
	if item.Type != "user_message" {
		return item, true
	}
	item.Text = sdk.StripChatHistory(item.Text)
	text, injected := sdk.StripSystemInjectedEnvelopeSuffix(item.Text)
	if !injected {
		return item, true
	}
	if text == "" {
		return item, false
	}
	item.Text = text
	return item, true
}

func visibleTimelineEntries(rows []sdk.TimelineEntry) []sdk.TimelineEntry {
	visible := make([]sdk.TimelineEntry, 0, len(rows))
	for _, row := range rows {
		item, isVisible := visibleUserTimelineItem(row.Item)
		if !isVisible {
			continue
		}
		row.Item = item
		visible = append(visible, row)
	}
	return visible
}

// historyForRead collects what a read-only request answers from, never starting a provider for a
// runtime that was collected: the loaded runtime when there is one, the session file on disk when
// the runtime was closed.
func (s *Server) historyForRead(agentID string) (historyRead, error) {
	if s.runtimeForRead(agentID) == nil {
		rec, err := s.store.GetAgent(agentID)
		if err != nil {
			return historyRead{}, err
		}
		if rec != nil && rec.ProviderHistory != nil {
			rows := rec.ProviderHistory.Snapshot
			next := 1
			if len(rows) > 0 {
				next = timelineSeqEndOf(rows[len(rows)-1]) + 1
			}
			return historyRead{record: *rec, rows: rows, nextSeq: next, readable: true}, nil
		}
	}
	mp, collected, err := s.readRuntime(agentID)
	if err != nil {
		return historyRead{}, err
	}
	if mp != nil {
		rows := visibleTimelineEntries(mp.session.Timeline())
		return historyRead{record: mp.recordSnapshot(), rows: rows, nextSeq: mp.session.StreamSeq() + 1, readable: true}, nil
	}
	rows, ok := s.historyOnDisk(*collected)
	if ok {
		rows = visibleTimelineEntries(rows)
	}
	read := historyRead{record: *collected, rows: rows, readable: ok}
	// A collected agent has no live event stream to place the next sequence in, so a history with
	// no rows reports an empty window instead of a position nothing will ever use.
	if len(rows) > 0 {
		read.nextSeq = timelineSeqEndOf(rows[len(rows)-1]) + 1
	}
	return read, nil
}
