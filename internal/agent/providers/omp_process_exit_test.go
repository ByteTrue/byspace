package providers

import (
	"errors"
	"testing"
	"time"
)

func TestOMPProcessExitClearsPendingPermissions(t *testing.T) {
	s := &OMPManagedSession{status: "running", turnID: "turn-1", finish: make(chan struct{}), pendingPermissions: map[string]map[string]any{"p1": {"id": "p1"}}, subs: map[int]func(map[string]any){}}
	events := make(chan map[string]any, 1)
	s.OnEvent(func(event map[string]any) { events <- event })
	s.handleOMPProcessExit(errors.New("process exited (code 1)"))
	if s.Status() != "closed" || len(s.PendingPermissions()) != 0 {
		t.Fatalf("status=%q pending=%+v", s.Status(), s.PendingPermissions())
	}
	select {
	case event := <-events:
		if event["requestId"] != "p1" {
			t.Fatalf("event=%#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("resolution not emitted")
	}
}
