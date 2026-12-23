package providers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestOMPAbortSendsOutsideSessionLockAndResolvesPermissions(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{}, sends: make(chan map[string]any, 1)}
	s := &OMPManagedSession{transport: transport, status: "running", turnID: "turn-1", finish: make(chan struct{}), pendingPermissions: map[string]map[string]any{"p1": {"id": "p1"}}, subs: map[int]func(map[string]any){}}
	events := make(chan map[string]any, 1)
	s.OnEvent(func(event map[string]any) {
		if event["type"] == "permission_resolved" {
			events <- event
		}
	})
	if err := s.Abort(context.Background()); err != nil {
		t.Fatal(err)
	}
	wire := <-transport.sends
	if wire["cancelled"] != true {
		t.Fatalf("wire=%#v", wire)
	}
	select {
	case event := <-events:
		if event["requestId"] != "p1" {
			t.Fatalf("event=%#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("permission resolution not emitted")
	}
	if len(s.PendingPermissions()) != 0 || s.Status() != "idle" {
		t.Fatalf("status=%q pending=%+v", s.Status(), s.PendingPermissions())
	}
}

func TestOMPAbortKeepsPendingPermissionWhenCancelSendFails(t *testing.T) {
	transport := &failingSendTransport{err: errors.New("closed")}
	s := &OMPManagedSession{transport: transport, status: "running", finish: make(chan struct{}), pendingPermissions: map[string]map[string]any{"p1": {"id": "p1"}}}
	if err := s.Abort(context.Background()); err == nil || err.Error() != "closed" {
		t.Fatalf("abort error=%v", err)
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatalf("pending=%+v", s.PendingPermissions())
	}
}

type failingSendTransport struct{ err error }

func (*failingSendTransport) Request(context.Context, map[string]any) (map[string]any, error) {
	return nil, nil
}
func (f *failingSendTransport) Send(map[string]any) error { return f.err }
func (*failingSendTransport) Done() <-chan struct{}       { return make(chan struct{}) }
func (*failingSendTransport) Err() error                  { return nil }
func (*failingSendTransport) Close() error                { return nil }
