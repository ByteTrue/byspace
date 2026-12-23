package providers

import (
	"context"
	"encoding/json"
	"testing"
)

type museInterruptRequest struct {
	method string
	params any
}

type museInterruptPeer struct {
	requests chan museInterruptRequest
	closed   bool
}

func (p *museInterruptPeer) Request(_ context.Context, method string, params any) (json.RawMessage, error) {
	p.requests <- museInterruptRequest{method, params}
	return json.RawMessage(`{}`), nil
}

func (p *museInterruptPeer) Close() error {
	p.closed = true
	return nil
}

func TestMuseAbortUsesNativeTurnInterruptAndWaitsForTerminal(t *testing.T) {
	peer := &museInterruptPeer{requests: make(chan museInterruptRequest, 1)}
	s := &MuseSession{id: "m", conn: peer, status: "running", activeTurnID: "turn-1", activeCommandID: "prompt-1", finish: make(chan struct{}), subs: map[int]func(map[string]any){}}
	done := make(chan error, 1)
	go func() { done <- s.Abort(t.Context()) }()
	request := <-peer.requests
	params := request.params.(map[string]any)
	if request.method != "turn/interrupt" || params["sessionId"] != "m" || params["turnId"] != "turn-1" || params["commandId"] == "prompt-1" {
		t.Fatalf("interrupt request = %#v", request)
	}
	s.handleNotification("turn/completed", map[string]any{"sessionId": "m", "turnId": "turn-1", "terminal": "cancelled"})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.Status() != "idle" || peer.closed {
		t.Fatalf("confirmed interruption status=%s closed=%t", s.Status(), peer.closed)
	}
}

func TestMuseUnconfirmedAbortClosesRuntimeInsteadOfInventingCompletion(t *testing.T) {
	peer := &museInterruptPeer{requests: make(chan museInterruptRequest, 1)}
	s := &MuseSession{id: "m", conn: peer, status: "running", activeTurnID: "turn-1", activeCommandID: "prompt-1", finish: make(chan struct{}), subs: map[int]func(map[string]any){}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Abort(ctx) }()
	<-peer.requests
	cancel()
	err := <-done
	if err == nil || err.Error() != "Muse did not confirm cancellation; reopen the session before sending another prompt" || s.Status() != "closed" || !peer.closed {
		t.Fatalf("unconfirmed interruption err=%v status=%s closed=%t", err, s.Status(), peer.closed)
	}
}
