package providers

import "testing"

func TestCodexInterruptTerminatesOnlyRootTurnProcesses(t *testing.T) {
	c := newCodexTurnScript(t)
	c.start("earlier")(map[string]any{"turnId": "native-earlier"})
	c.handleNotificationOrRequest("item/started", nil, map[string]any{"params": map[string]any{
		"threadId": "root", "turnId": "native-earlier",
		"item": map[string]any{"id": "command-earlier", "type": "commandExecution", "processId": "process-earlier"},
	}})
	c.notifyTurn("turn/completed", "native-earlier", "completed")
	c.start("A")(map[string]any{"turnId": "native-A"})
	c.handleNotificationOrRequest("item/started", nil, map[string]any{"params": map[string]any{
		"threadId": "root", "turnId": "native-A",
		"item": map[string]any{"id": "command-A", "type": "commandExecution", "processId": "process-A"},
	}})

	params, reply := c.call("turn/interrupt", func() error { return c.Abort(c.ctx) })
	if params["turnId"] != "native-A" {
		t.Fatalf("interrupt target = %v", params)
	}
	reply(map[string]any{})

	terminateParams, terminateReply := c.call("thread/backgroundTerminals/terminate", func() error { return nil })
	if terminateParams["threadId"] != "root" || terminateParams["processId"] != "process-A" {
		t.Fatalf("termination target = %v", terminateParams)
	}
	terminateReply(map[string]any{"terminated": true})

	c.start("B")(map[string]any{"turnId": "native-B"})
	c.handleNotificationOrRequest("item/started", nil, map[string]any{"params": map[string]any{
		"threadId": "root", "turnId": "native-B",
		"item": map[string]any{"id": "command-B", "type": "commandExecution", "processId": "process-B"},
	}})
	c.handleNotificationOrRequest("item/started", nil, map[string]any{"params": map[string]any{
		"threadId": "child", "turnId": "native-A",
		"item": map[string]any{"id": "child-command", "type": "commandExecution", "processId": "child-process"},
	}})
	c.handleNotificationOrRequest("item/started", nil, map[string]any{"params": map[string]any{
		"threadId": "root", "turnId": "native-A",
		"item": map[string]any{"id": "late-command-A", "type": "commandExecution", "processId": "process-A-late"},
	}})
	select {
	case request := <-c.wire:
		if request["method"] != "thread/backgroundTerminals/terminate" || request["params"].(map[string]any)["processId"] != "process-A-late" {
			t.Fatalf("late termination target = %v", request)
		}
		if err := c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"terminated": true}}); err != nil {
			t.Fatal(err)
		}
	case <-c.ctx.Done():
		t.Fatal(c.ctx.Err())
	}
	if id, _ := c.ActiveTurn(); id != "turn_3" {
		t.Fatalf("late A notification changed active turn: %q", id)
	}
	select {
	case req := <-c.wire:
		t.Fatalf("newer turn process was terminated: %v", req)
	default:
	}
}

func TestCodexRejectedInterruptDoesNotTerminateTerminalProcesses(t *testing.T) {
	c := newCodexTurnScript(t)
	c.start("A")(map[string]any{"turnId": "native-A"})
	c.handleNotificationOrRequest("item/started", nil, map[string]any{"params": map[string]any{
		"threadId": "root", "turnId": "native-A",
		"item": map[string]any{"id": "command-A", "type": "commandExecution", "processId": "process-A"},
	}})

	done := make(chan error, 1)
	go func() { done <- c.Abort(c.ctx) }()
	request := <-c.wire
	if request["method"] != "turn/interrupt" {
		t.Fatalf("request = %v", request)
	}
	if err := c.replies.Encode(map[string]any{"id": request["id"], "error": map[string]any{"message": "rejected"}}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("rejected interrupt succeeded")
	}
	select {
	case terminal := <-c.wire:
		t.Fatalf("rejected interrupt terminated a process: %v", terminal)
	default:
	}
}
