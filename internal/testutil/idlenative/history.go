package idlenative

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type conversation struct {
	ID       string    `json:"id"`
	Messages []Message `json:"messages"`
}

// WithConversation gives the peer a durable native store, independent of daemon history.
// In this mode a missing --session or session/load creates a genuinely new conversation.
func WithConversation(t *testing.T, env []string, path, handle, id string, messages []Message) []string {
	t.Helper()
	raw, err := json.Marshal(map[string]conversation{handle: {ID: id, Messages: messages}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return append(env, "BYSPACE_IDLE_NATIVE_HISTORY="+path)
}

type peerHistory struct {
	path     string
	handle   string
	sessions map[string]conversation
}

func loadPeerHistory() *peerHistory {
	path := os.Getenv("BYSPACE_IDLE_NATIVE_HISTORY")
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		os.Exit(5)
	}
	h := &peerHistory{path: path}
	if json.Unmarshal(raw, &h.sessions) != nil {
		os.Exit(6)
	}
	return h
}

func (h *peerHistory) open(handle string, replace bool) bool {
	if handle != "" && !replace {
		if _, ok := h.sessions[handle]; !ok {
			return false
		}
		h.handle = handle
		return true
	}
	h.handle = fmt.Sprintf("fresh-%d", os.Getpid())
	h.sessions[h.handle] = conversation{ID: h.handle, Messages: []Message{}}
	h.save()
	return true
}

func (h *peerHistory) save() {
	raw, err := json.Marshal(h.sessions)
	if err != nil || os.WriteFile(h.path, raw, 0600) != nil {
		os.Exit(7)
	}
}

func (h *peerHistory) prompt(text string) string {
	c := h.sessions[h.handle]
	parts := make([]string, 0, len(c.Messages)+1)
	for _, msg := range c.Messages {
		parts = append(parts, msg.Text)
	}
	parts = append(parts, text)
	reply := "retained: " + strings.Join(parts, " | ")
	c.Messages = append(c.Messages, Message{Role: "user", Text: text}, Message{Role: "assistant", Text: reply})
	h.sessions[h.handle] = c
	h.save()
	return reply
}

func (h *peerHistory) replay(encoder *json.Encoder) {
	for i, msg := range h.sessions[h.handle].Messages {
		kind := "user_message_chunk"
		if msg.Role == "assistant" {
			kind = "agent_message_chunk"
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
			"sessionId": h.sessions[h.handle].ID,
			"update":    map[string]any{"sessionUpdate": kind, "messageId": fmt.Sprintf("history-%d", i), "content": map[string]any{"type": "text", "text": msg.Text}},
		}})
	}
}
