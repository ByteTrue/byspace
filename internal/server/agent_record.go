package server

import "github.com/ByteTrue/byspace/internal/store"

// recordMu is a leaf lock: code that holds it must not take s.mu or call back into the server.

// recordSnapshot returns a deep copy of the agent's record.
func (mp *managedAgent) recordSnapshot() store.AgentRecord {
	mp.recordMu.Lock()
	defer mp.recordMu.Unlock()
	return mp.record.Clone()
}

// A checkout guard only needs the path, not a copy of every conversation.
func (mp *managedAgent) recordCwd() string {
	mp.recordMu.Lock()
	defer mp.recordMu.Unlock()
	return mp.record.Cwd
}

// mutateRecord applies fn to the agent's record and returns a deep copy of the result. fn must
// only read and write rec and the agent's own session; it must not keep rec.
func (mp *managedAgent) mutateRecord(fn func(rec *store.AgentRecord)) store.AgentRecord {
	mp.recordMu.Lock()
	defer mp.recordMu.Unlock()
	fn(&mp.record)
	return mp.record.Clone()
}

// replaceRecord stores rec as the agent's record and returns a deep copy of it.
func (mp *managedAgent) replaceRecord(rec store.AgentRecord) store.AgentRecord {
	mp.recordMu.Lock()
	defer mp.recordMu.Unlock()
	mp.record = rec.Clone()
	return mp.record.Clone()
}

// Stream delivery needs only the visibility flags, not a deep copy per token.
func (mp *managedAgent) clientHidden() bool {
	mp.recordMu.Lock()
	defer mp.recordMu.Unlock()
	return isClientHiddenAgent(mp.record)
}
