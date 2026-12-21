package providers

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const museViewPageLimit = 1000
const museViewRecoveryPages = 100
const museViewCursorWindow = museViewPageLimit * museViewRecoveryPages

type museViewCursor struct {
	Cursor string
	Origin string
}

type museNotification struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

func (s *MuseSession) handleNotification(method string, raw any) {
	params, _ := raw.(map[string]any)
	s.notificationMu.Lock()
	defer s.notificationMu.Unlock()
	s.mu.Lock()
	closed := s.closed || s.status == "closed"
	s.mu.Unlock()
	if closed {
		return
	}
	if sid := museString(params["sessionId"]); sid != "" && sid != s.id {
		return
	}
	if s.viewRecovering {
		if len(s.bufferedView) >= museViewCursorWindow {
			s.stopMuseRecovery()
			s.failMuseRuntime(errors.New("Muse view recovery exceeded its notification buffer; reopen the session"))
			return
		}
		s.bufferedView = append(s.bufferedView, museNotification{method, params})
		return
	}
	if method == "view/gap" {
		go s.recoverMuseView(context.Background(), museString(params["after"]))
		return
	}
	s.applyMuseNotification(museNotification{method, params}, false)
	s.armMuseRecovery()
}

// notificationMu serializes projection and cursor updates. Network reads never hold it:
// MSP delivers notifications on the same reader that delivers request responses.
func (s *MuseSession) applyMuseNotification(event museNotification, replay bool) {
	if sid := museString(event.Params["sessionId"]); sid != "" && sid != s.id {
		return
	}
	cursor := museString(event.Params["viewCursor"])
	key := museViewCursor{Cursor: cursor}
	_, projected := event.Params["subagentOrigin"]
	if projected {
		origin, _ := json.Marshal(event.Params["subagentOrigin"])
		key.Origin = string(origin)
	}
	if cursor != "" && s.seenViewCursors[key] {
		return
	}
	owned := true
	if replay && event.Method == "turn/started" {
		s.mu.Lock()
		owned = s.activeTurnID != "" || (museString(event.Params["commandId"]) != "" && museString(event.Params["commandId"]) == s.activeCommandID)
		s.mu.Unlock()
	}
	if owned {
		s.processMuseNotification(event.Method, event.Params)
	}
	if cursor != "" {
		if s.seenViewCursors == nil {
			s.seenViewCursors = map[museViewCursor]bool{}
		}
		s.seenViewCursors[key] = true
		s.viewCursorOrder = append(s.viewCursorOrder, key)
		if len(s.viewCursorOrder) > museViewCursorWindow {
			s.viewCursorEvicted = true
			delete(s.seenViewCursors, s.viewCursorOrder[0])
			s.viewCursorOrder = s.viewCursorOrder[1:]
		}
		if !projected {
			s.viewCursor = cursor
		}
	}
}

func (s *MuseSession) recoverMuseView(ctx context.Context, after string) {
	s.recoverMuseViewAt(ctx, after, 0)
}

func (s *MuseSession) recoverMuseViewAt(ctx context.Context, after string, generation uint64) {
	s.notificationMu.Lock()
	s.mu.Lock()
	closed := s.closed || s.status == "closed"
	s.mu.Unlock()
	if closed || s.viewCursor == "" || (generation != 0 && generation != s.recoveryGeneration) {
		s.notificationMu.Unlock()
		return
	}
	if after != "" && !s.queueMuseGap(after) {
		s.notificationMu.Unlock()
		return
	}
	if s.viewRecovering {
		s.notificationMu.Unlock()
		return
	}
	cursor := s.recoveryRetryCursor
	if cursor == "" && len(s.recoveryGaps) > 0 {
		cursor = s.recoveryGaps[0]
		s.recoveryGaps = s.recoveryGaps[1:]
	}
	if cursor == "" {
		cursor = s.viewCursor
	}
	if s.viewCursorEvicted && !s.seenViewCursors[museViewCursor{Cursor: cursor}] && cursor != s.viewCursor {
		s.stopMuseRecovery()
		s.failMuseRuntime(errors.New("Muse view gap exceeds retained cursor coverage; reopen the session"))
		s.notificationMu.Unlock()
		return
	}
	s.viewRecovering = true
	if s.recoveryTimer != nil {
		s.recoveryTimer.Stop()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	s.recoveryCancel = cancel
	s.recoveryDone = make(chan struct{})
	complete := false
	s.notificationMu.Unlock()
	defer func() {
		cancel()
		s.notificationMu.Lock()
		s.recoveryCancel = nil
		close(s.recoveryDone)
		s.recoveryDone = nil
		s.mu.Lock()
		closed := s.closed || s.status == "closed"
		s.mu.Unlock()
		if !closed {
			if complete {
				s.recoveryRetryCursor = ""
			} else {
				s.recoveryRetryCursor = cursor
			}
			for _, event := range s.bufferedView {
				if event.Method == "view/gap" {
					if !s.queueMuseGap(museString(event.Params["after"])) {
						break
					}
				} else {
					s.applyMuseNotification(event, false)
				}
			}
		}
		s.bufferedView = nil
		s.viewRecovering = false
		s.armMuseRecovery()
		nextGap := !closed && complete && len(s.recoveryGaps) > 0
		s.notificationMu.Unlock()
		if nextGap {
			go s.recoverMuseView(context.Background(), "")
		}
	}()
	visited := map[string]bool{}
	for page := 0; page < museViewRecoveryPages; page++ {
		if visited[cursor] {
			return
		}
		visited[cursor] = true
		pageCtx, pageCancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := s.conn.Request(pageCtx, "view/page", map[string]any{"sessionId": s.id, "cursor": cursor, "direction": "forward", "limit": museViewPageLimit})
		pageCancel()
		if err != nil {
			return
		}
		var response struct {
			Events     []museNotification `json:"events"`
			NextCursor json.RawMessage    `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &response) != nil || response.Events == nil || len(response.Events) > museViewPageLimit || len(response.NextCursor) == 0 {
			return
		}
		var next *string
		if json.Unmarshal(response.NextCursor, &next) != nil || (next != nil && *next == "") {
			return
		}
		for _, event := range response.Events {
			if event.Method == "" || event.Params == nil {
				return
			}
		}
		s.notificationMu.Lock()
		if ctx.Err() != nil {
			s.notificationMu.Unlock()
			return
		}
		for _, event := range response.Events {
			if event.Method != "view/gap" {
				s.applyMuseNotification(event, true)
			}
		}
		if next != nil {
			s.viewCursor = *next
		}
		s.notificationMu.Unlock()
		if next == nil {
			complete = true
			return
		}
		cursor = *next
	}
}

// Gaps cannot supersede an incomplete page: their opaque cursors have no sortable
// relation. Drain the failed checkpoint first, then each distinct reported gap.
func (s *MuseSession) queueMuseGap(after string) bool {
	if after == "" {
		return true
	}
	for _, cursor := range s.recoveryGaps {
		if cursor == after {
			return true
		}
	}
	if len(s.recoveryGaps) >= museViewRecoveryPages {
		s.stopMuseRecovery()
		s.failMuseRuntime(errors.New("Muse view recovery exceeded its gap queue; reopen the session"))
		return false
	}
	s.recoveryGaps = append(s.recoveryGaps, after)
	return true
}

// Called with notificationMu held.
func (s *MuseSession) stopMuseRecovery() {
	s.recoveryGeneration++
	if s.recoveryTimer != nil {
		s.recoveryTimer.Stop()
		s.recoveryTimer = nil
	}
	if s.recoveryCancel != nil {
		s.recoveryCancel()
	}
}

// Every activity/turn boundary replaces the watchdog. A failed repair waits another
// full silence interval rather than spinning. Caller holds notificationMu.
func (s *MuseSession) armMuseRecovery() {
	s.recoveryGeneration++
	if s.recoveryTimer != nil {
		s.recoveryTimer.Stop()
		s.recoveryTimer = nil
	}
	s.mu.Lock()
	active := !s.closed && s.status == "running"
	s.mu.Unlock()
	if !active || s.viewRecovering {
		return
	}
	delay := s.recoverySilence
	if delay == 0 {
		delay = 2 * time.Minute
	}
	generation := s.recoveryGeneration
	s.recoveryTimer = time.AfterFunc(delay, func() { s.recoverMuseViewAt(context.Background(), "", generation) })
}
