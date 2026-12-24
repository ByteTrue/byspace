package server

import (
	"errors"
	"reflect"

	"github.com/ByteTrue/byspace/internal/store"
)

// Session identity excludes provider metadata and growing timeline snapshots.
// The frozen history and the handoff journal belong to the segment, even when
// its provider and native handle happen to match a replacement's.
func sameActiveSegment(current *store.AgentRecord, owner store.AgentRecord) bool {
	return current.ID == owner.ID && current.ArchivedAt == nil && owner.ArchivedAt == nil &&
		current.Provider == owner.Provider && current.ProviderHistory.SameSegment(owner.ProviderHistory)
}

func sameSessionOwner(current *store.AgentRecord, owner store.AgentRecord) bool {
	return sameActiveSegment(current, owner) && samePersistenceIdentity(current.Persistence, owner.Persistence)
}

func samePersistenceIdentity(a, b *store.AgentPersistenceHandle) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Provider != b.Provider || a.SessionID != b.SessionID {
		return false
	}
	return reflect.DeepEqual(a.NativeHandle, b.NativeHandle)
}

// projectPromptUpdate applies the same field-level change to disk, then to
// the admitted runtime. Read provider state before entering this serializer;
// neither callback may call the provider or send a frame.
func (s *Server) projectPromptUpdate(mp *managedPi, apply func(*store.AgentRecord)) (store.AgentRecord, error) {
	mp.projectionMu.Lock()
	defer mp.projectionMu.Unlock()
	return s.projectPromptUpdateLocked(mp, mp.recordSnapshot(), apply)
}

// Caller holds mp.projectionMu and passes the live snapshot taken under it.
func (s *Server) projectPromptUpdateLocked(mp *managedPi, owner store.AgentRecord, apply func(*store.AgentRecord)) (store.AgentRecord, error) {
	s.mu.Lock()
	active := s.agents[owner.ID] == mp && !mp.closing.Load()
	s.mu.Unlock()
	if !active {
		return store.AgentRecord{}, errors.New("agent session changed during send")
	}
	_, updated, err := s.store.UpdateAgent(owner.ID, func(current *store.AgentRecord) bool {
		if !sameSessionOwner(current, owner) {
			return false
		}
		apply(current)
		return true
	})
	if err != nil {
		return store.AgentRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !updated || s.agents[owner.ID] != mp || mp.closing.Load() {
		return store.AgentRecord{}, errors.New("agent record changed during send")
	}
	return mp.mutateRecord(apply), nil
}

// Only a persistence sync may establish a native handle. Two overlapping
// reports of the same handle are idempotent, not competing session owners.
func canPersistHandle(current *store.AgentRecord, owner store.AgentRecord, reported *store.AgentPersistenceHandle) bool {
	if !sameActiveSegment(current, owner) {
		return false
	}
	return samePersistenceIdentity(current.Persistence, owner.Persistence) || samePersistenceIdentity(current.Persistence, reported)
}
