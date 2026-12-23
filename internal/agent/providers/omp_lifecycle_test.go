package providers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOMPWaitForFinishReturnsImmediatelyWhileIdle(t *testing.T) {
	s := &OMPManagedSession{finish: closedSignal()}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := s.WaitForFinish(ctx); err != nil {
		t.Fatalf("idle wait = %v", err)
	}
}

func TestOMPNonTerminalAgentEndKeepsTurnRunning(t *testing.T) {
	s := &OMPManagedSession{finish: make(chan struct{}), status: "running", subs: map[int]func(map[string]any){}}
	s.handleEvent(map[string]any{"type": "agent_end", "isTerminal": false})
	if s.Status() != "running" {
		t.Fatalf("status = %q", s.Status())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := s.WaitForFinish(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait error = %v", err)
	}
}

func TestOMPProcessExitPropagatesToFinishWaiter(t *testing.T) {
	s := &OMPManagedSession{finish: make(chan struct{}), status: "closed", lastError: "OMP process exited unexpectedly"}
	s.finishLocked()
	err := s.WaitForFinish(context.Background())
	if err == nil || !strings.Contains(err.Error(), "OMP process exited") {
		t.Fatalf("wait error = %v", err)
	}
}
