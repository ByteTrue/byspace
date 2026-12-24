package server

import (
	"errors"
	"reflect"
	"time"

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

var errSessionChanged = errors.New("agent session changed before saving the update")

// Stamp the same owner for interactive, scheduled and Telegram prompts.
// A rejected write must stop dispatch, not leave an optimistic live stamp.
func (s *Server) stampAgentPrompt(mp *managedPi) (store.AgentRecord, error) {
	at := time.Now().UTC().Format(time.RFC3339Nano)
	return s.projectSessionUpdate(mp, mp.recordSnapshot(), func(rec *store.AgentRecord) {
		rec.UpdatedAt = laterRFC3339(rec.UpdatedAt, at)
		rec.LastUserMessageAt = &at
	})
}

// Both snapshots must come from the same registered runtime. Its initial
// sync can establish a handle between observations; an unrelated durable
// record must still pass the strict sameSessionOwner check before writing.
func sameRuntimeProjection(live, owner store.AgentRecord) bool {
	if owner.Persistence == nil {
		owner.Persistence = live.Persistence
	}
	return sameSessionOwner(&live, owner)
}

// Snapshot the owner before calling the provider. Its response may arrive
// after a handoff, even one that reuses the same native session ID.
func (s *Server) projectSessionUpdate(mp *managedPi, owner store.AgentRecord, apply func(*store.AgentRecord)) (store.AgentRecord, error) {
	mp.projectionMu.Lock()
	defer mp.projectionMu.Unlock()
	live := mp.recordSnapshot()
	if !sameRuntimeProjection(live, owner) {
		return store.AgentRecord{}, errSessionChanged
	}
	return s.projectSessionUpdateLocked(mp, live, apply)
}

// Caller holds mp.projectionMu and passes the live snapshot taken under it.
// Apply the same field-level change to disk, then to the admitted runtime.
// The callback must never call the provider or send a frame.
func (s *Server) projectSessionUpdateLocked(mp *managedPi, owner store.AgentRecord, apply func(*store.AgentRecord)) (store.AgentRecord, error) {
	s.mu.Lock()
	active := s.agents[owner.ID] == mp && !mp.closing.Load()
	s.mu.Unlock()
	if !active {
		return store.AgentRecord{}, errSessionChanged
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
		return store.AgentRecord{}, errSessionChanged
	}
	return mp.mutateRecord(apply), nil
}

// Status can block while the next turn starts. Compare the admission
// sequence inside the serializer shared with commitTurnStart.
func (s *Server) projectSettledStatus(mp *managedPi, owner store.AgentRecord, seq int64, status, at string) (store.AgentRecord, error) {
	mp.projectionMu.Lock()
	defer mp.projectionMu.Unlock()
	live, current := s.currentTurnRecord(mp, owner.ID, seq)
	if !current || !sameRuntimeProjection(live, owner) {
		return store.AgentRecord{}, errSessionChanged
	}
	return s.projectSessionUpdateLocked(mp, live, func(rec *store.AgentRecord) {
		rec.LastStatus = status
		rec.UpdatedAt = laterRFC3339(rec.UpdatedAt, at)
	})
}

// Only a persistence sync may establish a native handle. Two overlapping
// reports of the same handle are idempotent, not competing session owners.
func canPersistHandle(current *store.AgentRecord, owner store.AgentRecord, reported *store.AgentPersistenceHandle) bool {
	if !sameActiveSegment(current, owner) {
		return false
	}
	return samePersistenceIdentity(current.Persistence, owner.Persistence) || samePersistenceIdentity(current.Persistence, reported)
}
