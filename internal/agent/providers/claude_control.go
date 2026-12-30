package providers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type claudeControlResult struct {
	response map[string]any
	err      error
}

func (s *ClaudeSession) control(ctx context.Context, subtype string, fields map[string]any) (map[string]any, error) {
	return s.controlForTurn(ctx, "", subtype, fields)
}

func (s *ClaudeSession) controlForTurn(ctx context.Context, turnID, subtype string, fields map[string]any) (map[string]any, error) {
	request := map[string]any{"subtype": subtype}
	for key, value := range fields {
		request[key] = value
	}
	s.mu.Lock()
	if s.proc == nil {
		s.mu.Unlock()
		return nil, errors.New("claude process is not running")
	}
	// Claude interrupt has no native target. Serialize its write with admitting the next prompt.
	if turnID != "" && s.activeTurnID != turnID {
		s.mu.Unlock()
		return nil, nil
	}
	s.controlCounter++
	requestID := fmt.Sprintf("byspace-%s-%d", subtype, s.controlCounter)
	if s.pendingControls == nil {
		s.pendingControls = make(map[string]chan claudeControlResult)
	}
	ch := make(chan claudeControlResult, 1)
	s.pendingControls[requestID] = ch
	proc := s.proc
	if turnID == "" {
		s.mu.Unlock()
	}
	defer func() {
		s.mu.Lock()
		delete(s.pendingControls, requestID)
		s.mu.Unlock()
	}()
	err := proc.SendRaw(map[string]any{
		"type": "control_request", "request_id": requestID, "request": request,
	})
	if turnID != "" {
		s.mu.Unlock()
	}
	if err != nil {
		return nil, err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	select {
	case result := <-ch:
		return result.response, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *ClaudeSession) resolveControl(ev map[string]any) bool {
	envelope, _ := ev["response"].(map[string]any)
	requestID, _ := envelope["request_id"].(string)
	if requestID == "" {
		return false
	}
	s.mu.Lock()
	ch := s.pendingControls[requestID]
	delete(s.pendingControls, requestID)
	s.mu.Unlock()
	if ch == nil {
		return false
	}
	if envelope["subtype"] == "error" {
		message, _ := envelope["error"].(string)
		if message == "" {
			message = "Claude rejected the control request"
		}
		ch <- claudeControlResult{err: errors.New(message)}
		return true
	}
	if envelope["subtype"] != "success" {
		ch <- claudeControlResult{err: errors.New("invalid Claude control response: expected success or error")}
		return true
	}
	response, _ := envelope["response"].(map[string]any)
	ch <- claudeControlResult{response: response}
	return true
}

func (s *ClaudeSession) RewindFiles(ctx context.Context, messageID string) error {
	response, err := s.control(ctx, "rewind_files", map[string]any{
		"user_message_id": messageID, "dry_run": false,
	})
	if err != nil {
		return err
	}
	canRewind, _ := response["canRewind"].(bool)
	if !canRewind {
		if message, _ := response["error"].(string); message != "" {
			return sdk.RewindRefused{Err: errors.New(message)}
		}
		return sdk.RewindRefused{Err: errors.New("Claude has no file checkpoint for that message")}
	}
	return nil
}

func (s *ClaudeSession) failControls(err error) {
	s.mu.Lock()
	pending := s.pendingControls
	s.pendingControls = make(map[string]chan claudeControlResult)
	s.mu.Unlock()
	for _, ch := range pending {
		ch <- claudeControlResult{err: err}
	}
}
