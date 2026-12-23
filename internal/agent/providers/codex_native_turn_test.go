package providers

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

type codexTurnWire chan map[string]any

func (w codexTurnWire) Close() error { return nil }

func (w codexTurnWire) Write(data []byte) (int, error) {
	var request map[string]any
	if err := json.Unmarshal(data, &request); err != nil {
		return 0, err
	}
	w <- request
	return len(data), nil
}

type codexTurnScript struct {
	*CodexSession
	t       *testing.T
	ctx     context.Context
	wire    codexTurnWire
	replies *json.Encoder
	events  []map[string]any
}

func newCodexTurnScript(t *testing.T) *codexTurnScript {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	c := &codexTurnScript{t: t, ctx: ctx, wire: make(codexTurnWire, 10)}
	s := newCodexStreamTestSession(&c.events)
	c.CodexSession = s
	s.activeTurnID = ""
	s.threadID = "root"
	s.stdin = c.wire
	s.pending = map[int64]chan map[string]any{}
	s.permissionRPCIDs = map[string]any{}
	s.pendingPermissions = map[string]map[string]any{}
	s.collabAttempts = 3
	s.frames = frozenFrames(s.flushFramesOnTimer)
	reader, writer := io.Pipe()
	c.replies = json.NewEncoder(writer)
	done := make(chan struct{})
	go func() { defer close(done); s.readLoop(reader) }()
	t.Cleanup(func() { cancel(); writer.Close(); <-done; s.frames.Stop() })
	return c
}

func (c *codexTurnScript) call(method string, fn func() error) (map[string]any, func(map[string]any)) {
	c.t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case request := <-c.wire:
		if request["method"] != method {
			c.t.Fatalf("want %s, got %v", method, request)
		}
		return request["params"].(map[string]any), func(result map[string]any) {
			if err := c.replies.Encode(map[string]any{"id": request["id"], "result": result}); err != nil {
				c.t.Fatal(err)
			}
			if err := <-done; err != nil {
				c.t.Fatal(err)
			}
		}
	case err := <-done:
		c.t.Fatalf("missing %s: %v", method, err)
	case <-c.ctx.Done():
		c.t.Fatal(c.ctx.Err())
	}
	return nil, nil
}

func (c *codexTurnScript) start(message string) func(map[string]any) {
	_, reply := c.call("turn/start", func() error { return c.Prompt(c.ctx, message, nil) })
	return reply
}

func (c *codexTurnScript) steer(id string) {
	params, reply := c.call("turn/steer", func() error { return c.Steer(c.ctx, "S", nil) })
	if params["expectedTurnId"] != id {
		c.t.Fatalf("steer target %v, want %s", params, id)
	}
	reply(map[string]any{"turnId": id})
}

func TestCodexNativeStartRejected(t *testing.T) {
	for _, started := range []bool{false, true} {
		c := newCodexTurnScript(t)
		done := make(chan error, 1)
		go func() { done <- c.Prompt(c.ctx, "A", nil) }()
		var req map[string]any
		select {
		case req = <-c.wire:
		case <-c.ctx.Done():
			t.Fatal(c.ctx.Err())
		}
		if started {
			c.notifyTurn("turn/started", "native-A", "inProgress")
		}
		if err := c.replies.Encode(map[string]any{"id": req["id"], "error": map[string]any{"message": "rejected"}}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err == nil || err.Error() != "codex rpc error: rejected" {
			t.Fatalf("lost rejection: %v", err)
		}
		if started {
			c.steer("native-A")
			continue
		}
		if id, _ := c.ActiveTurn(); id != "" || c.pendingUserLocal {
			t.Fatalf("rejected prompt still active: %q, pending=%v", id, c.pendingUserLocal)
		}
		if err := c.Abort(c.ctx); err != nil {
			t.Fatalf("idle stop: %v", err)
		}
		c.start("B")(map[string]any{"turnId": "native-B"})
		c.steer("native-B")
	}
}

func TestCodexAbortWaitDoesNotCaptureNextTurn(t *testing.T) {
	c := newCodexTurnScript(t)
	startA := c.start("A")
	done := make(chan error, 1)
	go func() { done <- c.Abort(c.ctx) }()
	select {
	case req := <-c.wire:
		t.Fatalf("interrupt sent before A identity: %v", req)
	case err := <-done:
		t.Fatalf("abort returned before A settled: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
	startA(map[string]any{})
	c.notifyTurn("turn/completed", "", "completed")
	startB := c.start("B")
	startB(map[string]any{"turnId": "native-B"})
	if err := <-done; err != nil {
		t.Fatalf("abort A: %v", err)
	}
	if id, _ := c.ActiveTurn(); id != "turn_2" {
		t.Fatalf("abort changed next turn: active=%q", id)
	}
	select {
	case req := <-c.wire:
		t.Fatalf("abort A interrupted another turn: %v", req)
	default:
	}
	c.steer("native-B")
}

func TestCodexNativeStart(t *testing.T) {
	t.Run("response before notification", func(t *testing.T) {
		c := newCodexTurnScript(t)
		c.start("A")(map[string]any{"turn": map[string]any{"id": "native-A"}})
		c.steer("native-A")
	})
	t.Run("notification before response", func(t *testing.T) {
		c := newCodexTurnScript(t)
		reply := c.start("A")
		c.handleNotificationOrRequest("turn/started", nil, map[string]any{"params": map[string]any{"turnId": "native-A"}})
		c.steer("native-A")
		reply(map[string]any{})
	})
	for _, op := range []string{"steer", "abort"} {
		t.Run("missing ID during "+op, func(t *testing.T) {
			c := newCodexTurnScript(t)
			reply := c.start("A")
			done := make(chan error, 1)
			go func() {
				if op == "steer" {
					done <- c.Steer(c.ctx, "S", nil)
				} else {
					done <- c.Abort(c.ctx)
				}
			}()
			if op == "steer" {
				select {
				case req := <-c.wire:
					t.Fatalf("sent RPC without turn identity: %v", req)
				case err := <-done:
					if err == nil || err == context.DeadlineExceeded {
						t.Fatalf("want explicit rejection, got %v", err)
					}
				case <-c.ctx.Done():
					t.Fatal(c.ctx.Err())
				}
				reply(map[string]any{"turnId": "native-A"})
				c.steer("native-A")
				return
			}
			c.pendingPermissions["approval-1"] = map[string]any{"kind": "command"}
			select {
			case req := <-c.wire:
				t.Fatalf("interrupt sent without turn identity: %v", req)
			case err := <-done:
				t.Fatalf("interrupt returned before turn identity: %v", err)
			case <-time.After(10 * time.Millisecond):
			}
			c.notifyTurn("turn/started", "native-A", "inProgress")
			select {
			case req := <-c.wire:
				if req["method"] != "turn/interrupt" || req["params"].(map[string]any)["turnId"] != "native-A" {
					t.Fatalf("interrupt request = %+v", req)
				}
				if err := c.replies.Encode(map[string]any{"id": req["id"], "result": map[string]any{}}); err != nil {
					t.Fatal(err)
				}
			case <-c.ctx.Done():
				t.Fatal(c.ctx.Err())
			}
			if err := <-done; err != nil {
				t.Fatalf("interrupt failed after turn identification: %v", err)
			}
			if len(c.PendingPermissions()) != 0 {
				t.Fatal("interrupt did not clear pending permission")
			}
			if len(c.events) == 0 || c.events[len(c.events)-1]["type"] != "byspace_turn_canceled" {
				t.Fatalf("missing canceled-turn event: %+v", c.events)
			}
			reply(map[string]any{"turnId": "native-A"})
		})
	}
}

func (c *codexTurnScript) notifyTurn(method, id, status string) {
	c.handleNotificationOrRequest(method, nil, map[string]any{"params": map[string]any{"threadId": "root", "turn": map[string]any{"id": id, "status": status}}})
}

func TestCodexNativeLateTurn(t *testing.T) {
	for _, late := range []string{"interrupt reply", "completion", "completion before B identity", "missing interrupted identity", "started", "start reply"} {
		t.Run(late, func(t *testing.T) {
			c := newCodexTurnScript(t)
			startA := c.start("A")
			c.notifyTurn("turn/started", "native-A", "inProgress")
			if late != "start reply" {
				startA(map[string]any{"turnId": "native-A"})
			}
			params, ack := c.call("turn/interrupt", func() error { return c.Abort(c.ctx) })
			if params["turnId"] != "native-A" {
				t.Fatalf("interrupt target %v", params)
			}
			if late == "interrupt reply" {
				c.notifyTurn("turn/completed", "native-A", "interrupted")
			} else {
				ack(map[string]any{})
			}
			if id, _ := c.ActiveTurn(); id != "" {
				t.Fatalf("A still running: %s", id)
			}
			startB := c.start("B")
			if late != "completion before B identity" {
				startB(map[string]any{"turnId": "native-B"})
			}
			b, _ := c.ActiveTurn()
			c.handleNotificationOrRequest("item/started", nil, codexItem("item/started", map[string]any{"type": "commandExecution", "id": "tool-B", "command": "pwd"}))
			c.handleNotificationOrRequest("item/commandExecution/requestApproval", 9, map[string]any{"params": map[string]any{"turnId": "native-B"}})
			c.handleNotificationOrRequest("item/agentMessage/delta", nil, map[string]any{"params": map[string]any{"delta": "part one"}})
			waiter := make(chan error, 1)
			c.finishWaiters = append(c.finishWaiters, waiter)
			before := len(c.events)
			switch late {
			case "interrupt reply":
				ack(map[string]any{})
			case "completion":
				c.notifyTurn("turn/completed", "native-A", "interrupted")
			case "completion before B identity":
				c.notifyTurn("turn/completed", "native-A", "completed")
				startB(map[string]any{"turnId": "native-B"})
			case "missing interrupted identity":
				c.notifyTurn("turn/completed", "", "interrupted")
			case "started":
				c.notifyTurn("turn/started", "native-A", "inProgress")
			case "start reply":
				startA(map[string]any{"turnId": "native-A"})
			}
			if id, _ := c.ActiveTurn(); id != b || len(c.PendingPermissions()) != 1 || len(waiter) != 0 || len(c.events) != before {
				t.Errorf("late A changed B: active=%q permissions=%d waiter=%d events=%v", id, len(c.PendingPermissions()), len(waiter), c.events[before:])
			}
			c.handleNotificationOrRequest("item/agentMessage/delta", nil, map[string]any{"params": map[string]any{"delta": " two"}})
			if got := c.LastAssistantText(); got != "part one two" {
				t.Errorf("B text %q", got)
			}
			var running bool
			for _, entry := range c.Timeline() {
				if entry.Item.CallID == "tool-B" && entry.Item.Status == "running" {
					running = true
				}
			}
			if !running {
				t.Errorf("B tool no longer running")
			}
			if !t.Failed() {
				c.steer("native-B")
				c.notifyTurn("turn/completed", "native-B", "completed")
				if len(waiter) != 1 {
					t.Error("matching B completion did not release waiter")
				}
			}
		})
	}
}
