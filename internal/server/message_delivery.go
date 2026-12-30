package server

import (
	"context"
	"encoding/json"
)

func (s *Server) handleMessageDelivery(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		AgentID   string `json:"agentId"`
		RequestID string `json:"requestId"`
		MessageID string `json:"messageId"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return
	}
	// A receipt must not confirm the existence of a private helper.
	status, seq := "unknown", int64(0)
	rec, err := s.store.GetAgent(req.AgentID)
	if err == nil && rec != nil && !isClientHiddenAgent(*rec) {
		status, seq, err = s.store.MessageReceipt(req.AgentID, normalizeOptimisticMessageID(req.MessageID))
	}
	var problem any
	if err != nil {
		problem = "Unable to read message receipt"
	}
	reply := map[string]any{
		"agentId": req.AgentID, "requestId": req.RequestID, "messageId": req.MessageID, "status": status, "error": problem,
	}
	if seq > 0 {
		reply["seq"] = seq
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.message.get_delivery.response", reply)
}
