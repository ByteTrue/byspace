package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

// A switch has its own RPC so an older daemon can never interpret it as
// an empty prompt. Its receipt uses the same durable lookup as a send.
func (s *Server) handleSwitchAgentProvider(ctx context.Context, sink frameSink, raw json.RawMessage) {
	const kind = "agent.provider.switch.request"
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.SwitchAgentProviderRequest](kind, raw)
	if s.queueRequestTarget(ctx, sink, kind, raw, req.AgentId, err) == nil {
		return
	}
	actor, _ := s.verifiedChiefActor(sink, "", false)
	err = s.switchAgentProvider(ctx, req, actor)
	_ = s.sendSessionMsg(ctx, sink, "agent.provider.switch.response", map[string]any{
		"requestId": req.RequestId, "agentId": req.AgentId, "messageId": req.MessageId, "error": errorText(err),
	})
}

func (s *Server) switchAgentProvider(ctx context.Context, req protocoldto.SwitchAgentProviderRequest, actor string) error {
	raw, err := json.Marshal(req.ProviderSwitch)
	if err != nil {
		return err
	}
	var choice providerSwitchSelection
	if err = json.Unmarshal(raw, &choice); err != nil {
		return err
	}
	digest := fmt.Sprintf("switch:%t:%x", req.Interrupt, sha256.Sum256(raw))
	done, err := s.store.ReserveDelivery(req.AgentId, req.MessageId, digest)
	if err != nil || done {
		return err
	}
	mp, release, err := s.switchProviderForTurn(ctx, req.AgentId, choice, req.Interrupt, actor)
	if err != nil {
		return errors.Join(err, s.store.FinishDelivery(req.AgentId, req.MessageId, false))
	}
	defer release()
	defer s.releasePromptAdmission(mp)
	return s.store.FinishDelivery(req.AgentId, req.MessageId, true)
}
