package providers

import (
	"sync"
	"testing"
)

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

	// Abort waits for terminal cleanup, so answer both requests before joining it.
	var abort sync.WaitGroup
	var abortErr error
	abort.Go(func() { abortErr = c.Abort(c.ctx) })
	t.Cleanup(abort.Wait)
	params := nativeJobReply(t, c, "turn/interrupt", map[string]any{})
	rootTurn := params["threadId"] == "root" && params["turnId"] == "native-A"
	if !rootTurn {
		t.Fatalf("interrupt target = %v", params)
	}
	terminateParams := nativeJobReply(t, c, "thread/backgroundTerminals/terminate", map[string]any{"terminated": true})
	rootProcess := terminateParams["threadId"] == "root" && terminateParams["processId"] == "process-A"
	if !rootProcess {
		t.Fatalf("termination target = %v", terminateParams)
	}
	abort.Wait()
	if abortErr != nil {
		t.Fatal(abortErr)
	}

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
	lateParams := nativeJobReply(t, c, "thread/backgroundTerminals/terminate", map[string]any{"terminated": true})
	lateRootProcess := lateParams["threadId"] == "root" && lateParams["processId"] == "process-A-late"
	if !lateRootProcess {
		t.Fatalf("late termination target = %v", lateParams)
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
