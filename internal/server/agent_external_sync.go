package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

var (
	errPiRuntimeBusy       = errors.New("pi runtime busy")
	errChiefRuntimeChanged = errors.New("chief runtime changed")
)

func (mp *managedPi) setPiSessionBaseline(path string) {
	if mp == nil {
		return
	}
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	mp.sessionBaselineMu.Lock()
	mp.sessionBaselinePath = path
	mp.sessionBaselineSize = info.Size()
	mp.sessionBaselineModTime = info.ModTime()
	mp.sessionBaselineMu.Unlock()
}

func (s *Server) markPiSessionBaseline(mp *managedPi) {
	if mp == nil {
		return
	}
	rec := mp.recordSnapshot()
	path := ""
	if rec.Persistence != nil {
		path = stringifyHandle(rec.Persistence.NativeHandle)
		if path == "" {
			path = strings.TrimSpace(rec.Persistence.SessionID)
		}
	}
	if path != "" {
		mp.setPiSessionBaseline(path)
	}
}

func (s *Server) piSessionExternallyModified(mp *managedPi) bool {
	if mp == nil {
		return false
	}
	rec := mp.recordSnapshot()
	if !s.recordIsPiBacked(rec) {
		return false
	}
	mp.sessionBaselineMu.Lock()
	path := mp.sessionBaselinePath
	size := mp.sessionBaselineSize
	modTime := mp.sessionBaselineModTime
	mp.sessionBaselineMu.Unlock()
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if info.Size() != size {
		return true
	}
	// Some filesystems round mtimes; size catches ordinary appends, mtime catches rewrites.
	return !info.ModTime().Equal(modTime)
}

func sameTimelineEntryPrefix(a, b sdk.TimelineEntry) bool {
	return a.Item.Type == b.Item.Type &&
		a.Item.Text == b.Item.Text &&
		a.Item.MessageID == b.Item.MessageID &&
		a.Item.CallID == b.Item.CallID &&
		a.Item.Name == b.Item.Name &&
		a.Item.Content == b.Item.Content &&
		a.Item.Status == b.Item.Status &&
		a.Item.CustomType == b.Item.CustomType
}

func timelineExtends(previous, next []sdk.TimelineEntry) bool {
	if len(next) < len(previous) {
		return false
	}
	for i := range previous {
		if !sameTimelineEntryPrefix(previous[i], next[i]) {
			return false
		}
	}
	return true
}

func recordWithPiSessionState(rec store.AgentRecord, state *sdk.SessionState) store.AgentRecord {
	if state == nil {
		return rec
	}
	sessionFile := strings.TrimSpace(state.SessionFile)
	sessionID := strings.TrimSpace(state.SessionID)
	if sessionFile == "" && sessionID == "" {
		return rec
	}
	if rec.Persistence == nil {
		rec.Persistence = &store.AgentPersistenceHandle{Provider: "pi"}
	}
	if sessionFile != "" {
		rec.Persistence.NativeHandle = sessionFile
		if sessionID == "" {
			sessionID = sessionFile
		}
	} else if strings.TrimSpace(stringifyHandle(rec.Persistence.NativeHandle)) == "" {
		rec.Persistence.NativeHandle = sessionID
	}
	if sessionID != "" {
		rec.Persistence.SessionID = sessionID
	}
	return rec
}

// reloadPiRuntimeFromDisk replaces a live Pi runtime with a fresh process that reads the current
// session JSONL. The old runtime is deliberately not allowed to overwrite the transcript with its
// stale in-memory leaf; the fresh provider process owns the session from here on.
func (s *Server) reloadPiRuntimeFromDisk(ctx context.Context, mp *managedPi) (*managedPi, error) {
	if mp == nil || mp.session == nil {
		return nil, errors.New("no session to reload")
	}
	for attempt := 0; attempt < 3; attempt++ {
		rec := mp.recordSnapshot()
		s.mu.Lock()
		registered := s.agents[rec.ID] == mp
		s.mu.Unlock()
		if !registered {
			return s.ensureAgentLoaded(rec.ID)
		}
		release := s.beginLifecycleMutation(rec.ID)
		s.mu.Lock()
		stillCurrent := s.agents[rec.ID] == mp
		admitted := mp.admittedPrompts > 0
		s.mu.Unlock()
		if !stillCurrent {
			release()
			continue
		}
		if admitted {
			release()
			return nil, fmt.Errorf("%w: session has a prompt in progress", errPiRuntimeBusy)
		}
		state, err := mp.session.GetState(ctx)
		if err != nil {
			release()
			return nil, err
		}
		if state != nil && state.IsCompacting {
			release()
			return nil, fmt.Errorf("%w: session is compacting", errPiRuntimeBusy)
		}
		if state != nil && state.IsStreaming {
			release()
			return nil, fmt.Errorf("%w: stop the running turn before reloading this session", errPiRuntimeBusy)
		}
		// The runtime's own GetState is authoritative: a newly created session may report its
		// file before the asynchronous persistence sync has written the handle to the store.
		reported := recordWithPiSessionState(rec.Clone(), state)
		if !samePersistenceIdentity(rec.Persistence, reported.Persistence) {
			// Commit a newly reported file before detaching. A failed write
			// must not leave the only runtime that knows the file closed.
			if err := s.persistSessionState(mp, state); err != nil {
				release()
				return nil, err
			}
			rec = mp.recordSnapshot()
		}
		previous := mp.session.Timeline()
		if err := s.detachAndCloseRuntime(rec.ID, mp); err != nil {
			release()
			if errors.Is(err, errChiefRuntimeChanged) {
				continue
			}
			return nil, err
		}

		restarted, err := s.startOrGetPiAgent(rec)
		if err != nil {
			release()
			return nil, err
		}
		if err := s.syncPiPersistenceChecked(restarted); err != nil {
			slog.Warn("pi external session reload could not persist its handle", "agent", rec.ID, "err", err)
		}
		if !timelineExtends(previous, restarted.session.Timeline()) {
			s.broadcastSessionMsg("agent.timeline.replacement", map[string]any{
				"agentId": rec.ID,
				"epoch":   s.epoch,
			})
		}
		release()
		return restarted, nil
	}
	return nil, fmt.Errorf("%w: agent runtime kept changing", errChiefRuntimeChanged)
}

// detachAndCloseRuntime unregisters a runtime and closes it for replacement. A failed close that
// did not actually stop the provider leaves the runtime registered and returns the error, so the
// replacement never runs beside a live old process.
func (s *Server) detachAndCloseRuntime(agentID string, mp *managedPi) error {
	s.mu.Lock()
	if s.agents[agentID] != mp {
		s.mu.Unlock()
		return errChiefRuntimeChanged
	}
	delete(s.agents, agentID)
	s.mu.Unlock()
	if err := mp.closeSession(); err != nil && mp.session.Status() != "closed" {
		mp.closing.Store(false)
		s.mu.Lock()
		if s.agents[agentID] == nil {
			s.agents[agentID] = mp
		}
		s.mu.Unlock()
		return fmt.Errorf("close previous runtime: %w", err)
	}
	s.revokeAgentMCPTokenQuietly(agentID)
	s.revokeAgentCredentialQuietly(agentID)
	return nil
}

// discardReplacementRuntime closes a failed replacement runtime during rollback. A close failure
// re-registers the surviving runtime so it is retained for cleanup instead of leaving two
// providers alive for the same agent.
func (s *Server) discardReplacementRuntime(agentID string, mp *managedPi) error {
	if mp == nil {
		return nil
	}
	s.mu.Lock()
	wasRegistered := s.agents[agentID] == mp
	if wasRegistered {
		delete(s.agents, agentID)
	}
	s.mu.Unlock()
	if err := mp.closeSession(); err != nil && mp.session.Status() != "closed" {
		mp.closing.Store(false)
		s.mu.Lock()
		if s.agents[agentID] == nil {
			s.agents[agentID] = mp
		}
		s.mu.Unlock()
		return fmt.Errorf("close replacement runtime: %w", err)
	}
	if wasRegistered {
		s.revokeAgentMCPTokenQuietly(agentID)
		s.revokeAgentCredentialQuietly(agentID)
	}
	return nil
}

// reloadExternallyModifiedPiRuntime is called before reads and prompts. It is best-effort: an
// active turn keeps the old runtime, and a failed reload is logged and left for the next request
// to surface as its normal load error.
func (s *Server) reloadExternallyModifiedPiRuntime(ctx context.Context, agentID string) {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp == nil || mp.session == nil || mp.session.Status() == "running" || !s.piSessionExternallyModified(mp) {
		return
	}
	if _, err := s.reloadPiRuntimeFromDisk(ctx, mp); err != nil {
		if errors.Is(err, errPiRuntimeBusy) || errors.Is(err, errChiefRuntimeChanged) {
			return
		}
		slog.Warn("pi external session reload failed", "agent", agentID, "err", err)
	}
}
