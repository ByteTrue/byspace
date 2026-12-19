package server

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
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

func (mp *managedPi) piSessionExternallyModified() bool {
	if mp == nil {
		return false
	}
	rec := mp.recordSnapshot()
	if rec.Provider != "" && rec.Provider != "pi" {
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
			return nil, errors.New("session has a prompt in progress")
		}
		state, err := mp.session.GetState(ctx)
		if err != nil {
			release()
			return nil, err
		}
		if state != nil && state.IsCompacting {
			release()
			return nil, errors.New("session is compacting")
		}
		if state != nil && state.IsStreaming {
			release()
			return nil, errors.New("stop the running turn before reloading this session")
		}
		previous := mp.session.Timeline()
		s.mu.Lock()
		if s.agents[rec.ID] == mp {
			delete(s.agents, rec.ID)
		}
		s.mu.Unlock()
		_ = mp.closeSession()

		restarted, err := s.startOrGetPiAgent(rec)
		if err != nil {
			release()
			return nil, err
		}
		// Providers used in unit fixtures (and a freshly created session whose transcript is not on
		// disk yet) can return no restored rows. Preserve what the user was already looking at rather
		// than blanking the timeline; real external edits restore rows from the JSONL instead.
		if len(restarted.session.Timeline()) == 0 && len(previous) > 0 {
			restarted.seedHistory(previous)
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
	return nil, errors.New("agent runtime kept changing")
}

// reloadExternallyModifiedPiRuntime is called before reads and prompts. It is best-effort: an
// active turn keeps the old runtime, and a failed reload is logged and left for the next request
// to surface as its normal load error.
func (s *Server) reloadExternallyModifiedPiRuntime(ctx context.Context, agentID string) {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp == nil || mp.session == nil || mp.session.Status() == "running" || !mp.piSessionExternallyModified() {
		return
	}
	if _, err := s.reloadPiRuntimeFromDisk(ctx, mp); err != nil {
		if strings.Contains(err.Error(), "stop the running turn") || strings.Contains(err.Error(), "prompt in progress") || strings.Contains(err.Error(), "session is compacting") {
			return
		}
		slog.Warn("pi external session reload failed", "agent", agentID, "err", err)
	}
}
