package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/coder/websocket"
)

// A decision can admit only one stage of a pending permission. Its terminal
// event is neither the command acknowledgement nor correlated RPC failure.
func waitPermitAdmission(ctx context.Context, ws *websocket.Conn, agentID, requestID string) error {
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			return err
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.Type != "session" {
			continue
		}
		payload := envelope.Message.Payload
		if payload["requestId"] != requestID {
			continue
		}
		switch envelope.Message.Type {
		case "agent.permission.respond.response":
			if payload["agentId"] == agentID {
				return nil
			}
		case "rpc_error":
			if requestType, ok := payload["requestType"].(string); ok && requestType != "agent.permission.respond.request" {
				continue
			}
			if target, ok := payload["agentId"].(string); ok && target != agentID {
				continue
			}
			message, _ := payload["error"].(string)
			if strings.TrimSpace(message) == "" {
				message = "the daemon rejected the permission response"
			}
			return errors.New(message)
		}
	}
}
