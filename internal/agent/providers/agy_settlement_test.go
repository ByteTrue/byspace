package providers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Done is evaluated only after WaitForFinish registers its waiter. This lets the
// peer complete on demand without relying on goroutine scheduling or a sleep.
type agyRegisteredWaitContext struct {
	context.Context
	registered chan struct{}
	once       sync.Once
}

func (c *agyRegisteredWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.registered) })
	return c.Context.Done()
}

func TestAGYRegisteredWaitFinishesBeforeTerminalDelivery(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("native-child"))
	agyWriteSteps(t, dir, "native-child", false, agyReply("native work"))
	updates := []map[string]any{{"sessionUpdate": "tool_call", "toolCallId": "right", "name": "invoke_subagent", "status": "completed", "rawOutput": "Created the following subagent:\n{\"conversationId\":\"native-child\"}"}}
	data, err := json.Marshal(updates)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "updates.json"), data, 0600); err != nil {
		t.Fatal(err)
	}

	started, terminal := make(chan struct{}), make(chan struct{})
	releaseStart, releaseTerminal := make(chan struct{}), make(chan struct{})
	var startOnce, terminalOnce sync.Once
	t.Cleanup(func() {
		startOnce.Do(func() { close(releaseStart) })
		terminalOnce.Do(func() { close(releaseTerminal) })
	})
	s.OnEvent(func(event map[string]any) {
		switch event["type"] {
		case "turn_start":
			close(started)
			<-releaseStart
		case "agent_end":
			close(terminal)
			<-releaseTerminal
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	await := func(ch <-chan struct{}, stage string) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("%s: %v", stage, ctx.Err())
		}
	}
	prompted := make(chan error, 1)
	go func() { prompted <- s.Prompt(ctx, "fixture turn", nil) }()
	await(started, "prompt admission")
	waitCtx := &agyRegisteredWaitContext{Context: ctx, registered: make(chan struct{})}
	finished := make(chan error, 1)
	go func() { finished <- s.WaitForFinish(waitCtx) }()
	await(waitCtx.registered, "finish waiter registration")
	startOnce.Do(func() { close(releaseStart) })
	select {
	case err := <-prompted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	await(terminal, "terminal delivery")
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("registered waiter missed native completion: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("registered waiter blocked behind terminal delivery: %v", ctx.Err())
	}
	if turn, _ := s.ActiveTurn(); turn != "" {
		t.Fatalf("completed turn remains active: %q", turn)
	}
	if err := s.WaitForFinish(ctx); err != nil {
		t.Fatalf("late waiter missed native completion: %v", err)
	}
	child, ok := s.GetSubagent("parent", "native-child")
	if !ok || child.ToolCallID == nil || *child.ToolCallID != "right" {
		t.Fatalf("native identity was not committed before completion: %#v", child)
	}
	rows := agyChildTimeline(t, s, "native-child")
	if len(rows) != 1 || rows[0].Item.Text != "native work" {
		t.Fatalf("native child transcript was not committed before completion: %#v", rows)
	}
	terminalOnce.Do(func() { close(releaseTerminal) })
}

func TestAGYExpiredWaitDoesNotPreventLaterNativeSettlement(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	if err := os.WriteFile(filepath.Join(dir, "updates.json"), []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	s.OnEvent(func(event map[string]any) {
		if event["type"] == "turn_start" {
			close(started)
			<-release
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	prompted := make(chan error, 1)
	go func() { prompted <- s.Prompt(ctx, "fixture turn", nil) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Expire only the caller's wait while prompt admission is gated. No sleep,
	// scheduler load, or enlarged action budget is needed to force the ordering.
	expired, expire := context.WithDeadline(ctx, time.Unix(0, 0))
	defer expire()
	if err := s.WaitForFinish(expired); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired wait = %v", err)
	}
	if turn, _ := s.ActiveTurn(); turn == "" {
		t.Fatal("wait deadline canceled the native turn")
	}
	once.Do(func() { close(release) })
	select {
	case err := <-prompted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := s.WaitForFinish(ctx); err != nil {
		t.Fatalf("native completion after expired wait = %v", err)
	}
	if turn, _ := s.ActiveTurn(); turn != "" {
		t.Fatalf("native turn did not settle: %q", turn)
	}
}
