package pi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// RewindSupport reports the native checkpoints this session actually owns.
// Pi navigates its conversation tree but has no session-scoped file revert.
func (s *Session) RewindSupport() (conversation, files, both bool) {
	return true, false, false
}

// RewindConversation moves pi's conversation leaf to the given user message.
//
// pi exposes no RPC for this: the only route is the integration extension's `byspace_tree`
// command, which calls `ctx.navigateTree(targetId)` inside the pi process. Prompts it, then
// waits for the BYSPACE_COMMAND_RESULT notification that carries the outcome.
func (s *Session) RewindConversation(ctx context.Context, messageID string) error {
	if err := s.checkToolGuard(ctx); err != nil {
		// The command inventory check precedes any tree navigation request.
		return sdk.RewindRefused{Err: err}
	}
	target := strings.TrimSpace(messageID)
	if target == "" {
		return sdk.RewindRefused{Err: fmt.Errorf("pi rewind requires a user message id")}
	}
	if s.Status() == "running" {
		// Navigating the tree mid-turn would race the model.
		return sdk.RewindRefused{Err: fmt.Errorf("cannot rewind the Pi conversation while a turn is active")}
	}

	requestID := fmt.Sprintf("rewind_%d", time.Now().UnixNano())
	resultCh := s.awaitCommandResult(requestID)
	timer := time.NewTimer(s.extensionTimeoutDuration())
	defer timer.Stop()

	payload, err := json.Marshal(map[string]string{"targetId": target, "requestId": requestID})
	if err != nil {
		return err
	}
	prompt := "/" + TreeExtensionCommand + " " + base64.RawURLEncoding.EncodeToString(payload)
	if _, err := s.proc.Request(ctx, map[string]any{"type": "prompt", "message": prompt}); err != nil {
		s.dropCommandWaiter(requestID)
		return err
	}

	select {
	case result := <-resultCh:
		if !result.ok {
			if result.err == "" {
				return fmt.Errorf("pi tree navigation failed")
			}
			return fmt.Errorf("%s", result.err)
		}
		return nil
	case <-timer.C:
		s.dropCommandWaiter(requestID)
		return fmt.Errorf("Pi extension result timed out for request %s", requestID)
	case <-ctx.Done():
		s.dropCommandWaiter(requestID)
		return ctx.Err()
	}
}

type commandResult struct {
	ok     bool
	err    string
	result json.RawMessage
}

// awaitCommandResult registers interest in a BYSPACE_COMMAND_RESULT with this request id.
func (s *Session) awaitCommandResult(requestID string) <-chan commandResult {
	ch := make(chan commandResult, 1)
	s.mu.Lock()
	if s.commandWaiters == nil {
		s.commandWaiters = make(map[string]chan commandResult)
	}
	s.commandWaiters[requestID] = ch
	s.mu.Unlock()
	return ch
}

func (s *Session) dropCommandWaiter(requestID string) {
	s.mu.Lock()
	delete(s.commandWaiters, requestID)
	s.mu.Unlock()
}

// handleCommandResultNotification resolves a pending rewind after the extension reports back.
//
// Like the capture handler, this runs from handleRawEvent with s.mu held.
func (s *Session) handleCommandResultNotification(text string) {
	rest, ok := strings.CutPrefix(text, CommandResultMarker)
	if !ok {
		return
	}
	var payload struct {
		RequestID string          `json:"requestId"`
		OK        bool            `json:"ok"`
		Error     string          `json:"error"`
		Result    json.RawMessage `json:"result"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(rest)), &payload) != nil || payload.RequestID == "" {
		return
	}
	ch, ok := s.commandWaiters[payload.RequestID]
	delete(s.commandWaiters, payload.RequestID)
	if !ok {
		return
	}
	select {
	case ch <- commandResult{ok: payload.OK, err: payload.Error, result: payload.Result}:
	default:
	}
}

// handleExtensionNotification routes a `ctx.ui.notify` payload from the integration extension.
//
// Return the request token only for a provider-confirmed checkpoint start.
func (s *Session) handleExtensionNotification(message string) string {
	trimmed := strings.TrimSpace(message)
	if token, ok := strings.CutPrefix(trimmed, ProviderTurnStartMarker); ok {
		return strings.TrimSpace(token)
	}
	if strings.HasPrefix(trimmed, CommandResultMarker) {
		s.handleCommandResultNotification(trimmed)
	} else if strings.HasPrefix(trimmed, EntryCaptureMarker) || strings.HasPrefix(trimmed, SubmittedUserEntryMarker) {
		s.handleEntryCaptureNotification(trimmed)
	}
	return ""
}

// handleEntryCaptureNotification records the pi tree entry id for each user message.
//
// Rewind needs it: the client sends a BySpace message id, but pi navigates by its own tree entry
// id. Without this mapping there is nothing to navigate to.
//
// The caller (handleRawEvent) already holds s.mu; this must not lock again. A re-entrant Lock
// on a Go mutex deadlocks the whole read loop, which froze the session the moment an extension
// emitted a capture on session_start — the agent accepted its prompt and then produced nothing,
// with no error anywhere.
func (s *Session) handleEntryCaptureNotification(message string) {
	rest := strings.TrimPrefix(strings.TrimPrefix(message, EntryCaptureMarker), SubmittedUserEntryMarker)
	var payload struct {
		Entries []struct {
			ID       string `json:"id"`
			ParentID string `json:"parentId"`
			Text     string `json:"text"`
		} `json:"entries"`
		Entry *struct {
			ID       string `json:"id"`
			ParentID string `json:"parentId"`
			Text     string `json:"text"`
		} `json:"entry"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(rest)), &payload) != nil {
		return
	}

	// The integration emits a capture at session_start even for an empty tree.
	s.ready = true

	record := func(id, text string) {
		if id == "" || text == "" {
			return
		}
		normalized := strings.TrimSpace(text)
		for index := range s.treeEntryCaptures {
			if s.treeEntryCaptures[index].id == id {
				s.treeEntryCaptures[index].text = normalized
				return
			}
		}
		s.treeEntryCaptures = append(s.treeEntryCaptures, piTreeEntryCapture{id: id, text: normalized})
	}
	for _, entry := range payload.Entries {
		record(entry.ID, entry.Text)
	}
	if payload.Entry != nil {
		record(payload.Entry.ID, payload.Entry.Text)
	}
}

// TreeEntryForMessage resolves a canonical message id to pi's tree entry id.
func (s *Session) TreeEntryForMessage(messageID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.TrimSpace(messageID)
	for targetIndex, entry := range s.timeline {
		item := entry.Item
		if item.Type != "user_message" || (item.MessageID != key && item.OptimisticMessageID != key) {
			continue
		}
		text := strings.TrimSpace(item.Text)
		occurrence := 0
		for index := 0; index < targetIndex; index++ {
			candidate := s.timeline[index].Item
			if candidate.Type == "user_message" && strings.TrimSpace(candidate.Text) == text {
				occurrence++
			}
		}
		matchedCapture := false
		for _, capture := range s.treeEntryCaptures {
			if capture.text != text {
				continue
			}
			matchedCapture = true
			if occurrence == 0 {
				return capture.id, true
			}
			occurrence--
		}
		if matchedCapture {
			return "", false
		}
	}
	return "", false
}

// SetCleanup registers a function to run when the session closes (the generated extension's
// temp directory, which must not outlive the agent).
func (s *Session) SetCleanup(fn func()) {
	s.mu.Lock()
	s.cleanup = fn
	s.mu.Unlock()
}
