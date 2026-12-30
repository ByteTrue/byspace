package server

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
)

// Only read the chosen Host. No subscription or prompt mutation crosses
// the link, so a missed response can be retrieved on a replacement route.
type reportRoute struct {
	mu     sync.Mutex
	handle *hostLinkOutboundRoute
	frames chan json.RawMessage
	ended  chan struct{}
	code   string
}

var errReportOffline = errors.New("Agent report route offline")

func (r *connectedHosts) reportConnection(server, registration string) (*hostLinkConnection, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Shutdown drains the link registry before canceling background tasks.
	// An empty registry in that window does not mean the Host was removed.
	if r.closed {
		return nil, errReportOffline
	}
	var row *storedConnectedHost
	for _, candidate := range r.rows {
		if candidate.ServerID != nil && *candidate.ServerID == server {
			if row != nil {
				return nil, errSubscriptionUnavailable
			}
			row = candidate
		}
	}
	if row != nil && (registration == "" || row.RegistrationID == registration) {
		if row.Status == "error" {
			return nil, errSubscriptionUnavailable
		}
		live := r.live[row.RegistrationID]
		if !row.Enabled || row.Status != "online" || live == nil || live.conn == nil {
			return nil, errReportOffline
		}
		return live.conn, nil
	}
	return nil, errSubscriptionUnavailable
}

func (s *Server) openReportRoute(ctx context.Context, row store.AgentSubscription, sender queueSender) (*reportRoute, error) {
	peer := row.Remote
	conn, err := s.connectedHosts.reportConnection(peer.ServerID, peer.Registration)
	if err != nil {
		return nil, err
	}
	route := &reportRoute{frames: make(chan json.RawMessage, 4), ended: make(chan struct{})}
	handle, problem := s.connectedHosts.openRoute(peer.ServerID, peer.ID, sender.AccountID, sender.SessionID, []string{"workspace.read"}, ctx.Done(), route.receive, nil, func(code, _ string) { route.code = code; close(route.ended) })
	if problem != nil {
		if problem.code == "permission_denied" || problem.code == "access_denied" {
			return nil, errSubscriptionUnavailable
		}
		return nil, errReportOffline
	}
	route.handle = handle
	if handle.conn != conn {
		handle.closeLocal()
		return nil, errReportOffline
	}
	if err := route.send(map[string]any{"type": "hello", "clientType": "cli", "protocolVersion": WSProtocolVersion}); err != nil {
		handle.closeLocal()
		return nil, err
	}
	if _, err := route.next(ctx); err != nil {
		handle.closeLocal()
		return nil, err
	}
	return route, nil
}

func (r *reportRoute) receive(data string) error {
	var frame struct {
		Type    string
		Message json.RawMessage
	}
	var tag struct{ Type string }
	if json.Unmarshal([]byte(data), &frame) != nil || frame.Type != "session" || json.Unmarshal(frame.Message, &tag) != nil {
		return nil
	}
	switch tag.Type {
	case "status", "rpc_error", "agent.subscription.read.response":
		select {
		case r.frames <- frame.Message:
		default:
			return errReportOffline
		}
	}
	return nil
}

func (r *reportRoute) send(value any) error {
	data, err := json.Marshal(value)
	if err != nil || r.handle.send(string(data)) != nil {
		select {
		case <-r.ended:
			return r.closeError()
		default:
			return errReportOffline
		}
	}
	return nil
}

func (r *reportRoute) closeError() error {
	switch r.code {
	case "permission_denied", "access_denied", "authentication_failed", "server_id_mismatch", "host_unknown":
		return errSubscriptionUnavailable
	}
	return errReportOffline
}

func (r *reportRoute) next(ctx context.Context) (json.RawMessage, error) {
	select {
	case <-ctx.Done():
		return nil, errReportOffline
	case <-r.ended:
		return nil, r.closeError()
	case raw := <-r.frames:
		return raw, nil
	}
}

type remoteResult = protocoldto.ReadAgentSubscriptionResponsePayload

func (r *reportRoute) read(ctx context.Context, target string, after *string) (remoteResult, error) {
	// Serialize observation and the pre-dispatch probe on one channel.
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil {
		return remoteResult{}, errReportOffline
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	id := newMessageID()
	req := protocoldto.ReadAgentSubscriptionRequest{Type: "agent.subscription.read.request", RequestId: id, AgentId: target, After: after}
	if err := r.send(map[string]any{"type": "session", "message": req}); err != nil {
		return remoteResult{}, err
	}
	raw, err := r.next(ctx)
	if err != nil {
		// A timed-out reply must never be mistaken for a later read.
		r.handle.closeLocal()
		return remoteResult{}, err
	}
	msg, err := protocoldto.DecodeProtocolMessage[protocoldto.ReadAgentSubscriptionResponse]("agent.subscription.read.response", raw)
	if err != nil || msg.Payload.RequestId != id || msg.Payload.AgentId != target {
		return remoteResult{}, errSubscriptionUnavailable
	}
	return msg.Payload, nil
}
