package providers

import (
	"context"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Discovery retains only two prompt previews, never a replay timeline.
// Access is serialized by ACPSession.mu with the reader of ACP notifications.
type acpImportHistory struct {
	sessionID       string
	hasConversation bool
	messageID       string
	current         string
	first           *string
	last            *string
}

func (h *acpImportHistory) flush() {
	preview := strings.Join(strings.Fields(h.current), " ")
	if preview != "" {
		runes := []rune(preview)
		if len(runes) > 160 {
			preview = string(runes[:160])
		}
		if h.first == nil {
			h.first = &preview
		}
		h.last = &preview
	}
	h.current = ""
	h.messageID = ""
}

func (s *ACPSession) collectImportUpdate(params map[string]any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.importHistory
	if h == nil {
		return false
	}
	id, _ := params["sessionId"].(string)
	if h.sessionID == "" || id != h.sessionID {
		return true
	}
	update, _ := params["update"].(map[string]any)
	kind, _ := update["sessionUpdate"].(string)
	switch kind {
	case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan":
		h.hasConversation = true
	}
	meta, _ := update["_meta"].(map[string]any)
	hidden, _ := meta["hideFromScrollback"].(bool)
	if kind != "user_message_chunk" || hidden {
		h.flush()
		return true
	}
	messageID, _ := update["messageId"].(string)
	if h.messageID != "" && messageID != h.messageID {
		h.flush()
	}
	h.messageID = messageID
	// Bound storage even if the provider streams an arbitrarily large prompt.
	const maxPromptBytes = 4096
	if len(h.current) < maxPromptBytes {
		text := extractACPChunkText(update)
		remaining := maxPromptBytes - len(h.current)
		if len(text) > remaining {
			text = text[:remaining]
		}
		h.current += text
	}
	return true
}

func (s *ACPSession) loadImportPreviews(ctx context.Context, deadline time.Time, canClose bool, entry *sdk.ImportableSession) (bool, error) {
	s.mu.Lock()
	s.importHistory = &acpImportHistory{sessionID: entry.ProviderHandleID}
	s.mu.Unlock()
	loadCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	loadCtx, loadCancel := context.WithTimeout(loadCtx, 30*time.Second)
	defer loadCancel()
	result, err := s.rpcCall(loadCtx, "session/load", map[string]any{"sessionId": entry.ProviderHandleID, "cwd": entry.Cwd, "mcpServers": []any{}})
	s.mu.Lock()
	h := s.importHistory
	h.flush()
	s.importHistory = &acpImportHistory{}
	s.mu.Unlock()
	if canClose && ctx.Err() == nil && time.Now().Before(deadline) {
		closeCtx, closeCancel := context.WithDeadline(ctx, deadline)
		closeCtx, closeTimeoutCancel := context.WithTimeout(closeCtx, 2*time.Second)
		// A failed close must not hide history that was successfully read.
		_, _ = s.rpcCall(closeCtx, "session/close", map[string]any{"sessionId": entry.ProviderHandleID})
		closeTimeoutCancel()
		closeCancel()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// A rejected or timed-out load is not evidence of an empty conversation.
	if err != nil || result == nil {
		return true, nil
	}
	entry.FirstPromptPreview = h.first
	entry.LastPromptPreview = h.last
	return h.hasConversation, nil
}
