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

// Notify records the already approved message in Pi's session without prompting the model.
func (s *Session) Notify(ctx context.Context, text string) error {
	return s.appendCustomMessage(ctx, customMessageRequest{Text: text, CustomType: "byspace-notification", Display: true})
}

// SeedHandoffContext appends hidden background context (for example an idle handoff) to Pi's
// session without starting a turn and without showing a synthetic message in the timeline. Pi
// includes custom messages in the model context for the next real user turn.
func (s *Session) SeedHandoffContext(ctx context.Context, text string) error {
	return s.appendCustomMessage(ctx, customMessageRequest{Text: text, CustomType: "byspace-handoff"})
}

func (s *Session) HandoffCapabilities() sdk.HandoffCapabilities {
	return sdk.HandoffCapabilities{SeedContext: true}
}

type customMessageRequest struct {
	Text       string
	CustomType string
	Display    bool
}

func (s *Session) appendCustomMessage(ctx context.Context, msg customMessageRequest) error {
	id := fmt.Sprintf("notify_%d", time.Now().UnixNano())
	payload, err := json.Marshal(map[string]any{
		"text": msg.Text, "requestId": id, "customType": msg.CustomType, "display": msg.Display,
	})
	if err != nil {
		return err
	}
	result := s.awaitCommandResult(id)
	defer s.dropCommandWaiter(id)
	_, err = s.proc.Request(ctx, map[string]any{"type": "prompt", "message": "/byspace_notify " + base64.RawURLEncoding.EncodeToString(payload)})
	if err != nil {
		return err
	}
	select {
	case res := <-result:
		if !res.ok {
			return fmt.Errorf("pi custom message: %s", res.err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) appendCustomMessageLocked(message map[string]any) map[string]any {
	if display, ok := message["display"].(bool); ok && !display {
		return nil
	}
	customType, _ := message["customType"].(string)
	customType = strings.TrimSpace(customType)
	if customType == "" || isSubagentExit(customType) {
		return nil
	}
	text := customMessageText(message["content"])
	item := TimelineItem{
		Type:   "tool_call",
		CallID: fmt.Sprintf("pi-custom-%d-%d", s.turnCounter, len(s.timeline)+1),
		Name:   customType,
		Status: "completed",
		Detail: map[string]any{"type": "plain_text", "text": text},
		Metadata: map[string]any{
			"synthetic":  true,
			"customType": customType,
			"details":    message["details"],
		},
		Error: nil,
	}
	if customType == "byspace-notification" {
		item = notificationItem(message, "")
	}
	idx := s.appendItemLocked(item)
	return map[string]any{"type": "byspace_stream_timeline", "seq": s.timeline[idx].SeqEnd, "turnId": s.activeTurnID, "item": s.timeline[idx].Item}
}

// The custom message event doesn't carry Pi's JSONL row ID. Use the identity
// persisted with the message both live and on replay, even for identical text.
func notificationItem(message map[string]any, rowID string) TimelineItem {
	details, _ := message["details"].(map[string]any)
	id, _ := details["messageId"].(string)
	if id == "" {
		id = rowID
	}
	return TimelineItem{Type: "assistant_message", Text: customMessageText(message["content"]), MessageID: id}
}

func customMessageText(content any) string {
	switch typed := content.(type) {
	case string:
		return typed
	case []any:
		parts := make([]string, 0, len(typed))
		for _, raw := range typed {
			block, _ := raw.(map[string]any)
			if text, _ := block["text"].(string); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}
