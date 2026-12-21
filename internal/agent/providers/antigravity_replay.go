package providers

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const antigravityReplayQuietPeriod = 200 * time.Millisecond

var antigravityReplayVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:[-+].+)?$`)

type antigravityLoadReplay struct {
	requestID    int64
	sessionID    string
	lastActivity time.Time
	finished     bool
	changed      chan struct{}
}

func (s *ACPSession) configureAntigravityReplay(initialized map[string]any) {
	info, _ := initialized["agentInfo"].(map[string]any)
	name, _ := info["name"].(string)
	version, _ := info["version"].(string)
	parts := antigravityReplayVersion.FindStringSubmatch(version)
	if !isAntigravity(s.provider) || name != "Antigravity ACP Server" || parts == nil {
		return
	}
	major, _ := strconv.Atoi(parts[1])
	minor, _ := strconv.Atoi(parts[2])
	patch, _ := strconv.Atoi(parts[3])
	s.mu.Lock()
	s.loadReplayEndsAtResponse = major > 1 || (major == 1 && (minor > 5 || (minor == 5 && patch >= 15)))
	s.mu.Unlock()
}

func (s *ACPSession) beginAntigravityLoadLocked(id int64, method string, params map[string]any) *antigravityLoadReplay {
	if !isAntigravity(s.provider) {
		return nil
	}
	if method == "session/prompt" {
		s.loadReplay = nil
	}
	if method != "session/load" {
		return nil
	}
	sessionID, _ := params["sessionId"].(string)
	replay := &antigravityLoadReplay{requestID: id, sessionID: sessionID, changed: make(chan struct{}, 1)}
	s.loadReplay = replay
	return replay
}

func (s *ACPSession) noteAntigravityLoadResponseLocked(id int64) {
	if replay := s.loadReplay; replay != nil && replay.requestID == id {
		replay.lastActivity = time.Now()
		replay.finished = s.loadReplayEndsAtResponse
	}
}

// Partial JSON lines count as activity too: old servers have no explicit replay end marker.
func (s *ACPSession) noteAntigravityReplayRead() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if replay := s.loadReplay; replay != nil && !replay.finished {
		replay.lastActivity = time.Now()
		select {
		case replay.changed <- struct{}{}:
		default:
		}
	}
}

func (s *ACPSession) waitAntigravityReplay(ctx context.Context, replay *antigravityLoadReplay) error {
	if replay == nil {
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		if replay.finished {
			s.mu.Unlock()
			return nil
		}
		if s.closed {
			s.mu.Unlock()
			return fmt.Errorf("acp connection closed during history replay")
		}
		remaining := time.Until(replay.lastActivity.Add(antigravityReplayQuietPeriod))
		if remaining <= 0 {
			replay.finished = true
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-replay.changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *ACPSession) skipAntigravityLateReplay(params map[string]any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	replay := s.loadReplay
	if replay == nil || !replay.finished || params["sessionId"] != replay.sessionID {
		return false
	}
	update, _ := params["update"].(map[string]any)
	switch update["sessionUpdate"] {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan":
		return true
	}
	return false
}
