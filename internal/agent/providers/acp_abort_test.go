package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func acpAbortPipe(t *testing.T) (*ACPSession, <-chan map[string]any, *json.Encoder) {
	t.Helper()
	in, stdin := io.Pipe()
	stdout, out := io.Pipe()
	t.Cleanup(func() { out.Close(); stdin.Close() })
	s := &ACPSession{
		sessionID: "sess", stdin: stdin,
		pending:            make(map[int64]chan map[string]any),
		permissionRPCIDs:   make(map[string]any),
		pendingPermissions: make(map[string]map[string]any),
		eventSubscribers:   make(map[int]func(map[string]any)),
	}
	s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
	events := []map[string]any{}
	s.eventSubscribers[1] = func(event map[string]any) { events = append(events, event) }
	go s.readLoop(stdout)
	wire := make(chan map[string]any, 8)
	go func() {
		dec := json.NewDecoder(in)
		for {
			var msg map[string]any
			if dec.Decode(&msg) != nil {
				return
			}
			wire <- msg
		}
	}()
	if err := s.Prompt(t.Context(), "first", nil); err != nil {
		t.Fatal(err)
	}
	if !hasTurnStartWithID(events) {
		t.Fatalf("ACP local admission has no turn identity: %v", events)
	}
	return s, wire, json.NewEncoder(out)
}

func hasTurnStartWithID(events []map[string]any) bool {
	for _, event := range events {
		if event["type"] != "turn_start" {
			continue
		}
		turnID, _ := event["turnId"].(string)
		return turnID != ""
	}
	return false
}

func TestACPAbortRequiresPromptSettlement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, wire, peer := acpAbortPipe(t)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := s.Abort(ctx); err != nil {
			t.Fatal(err)
		}
		first := <-wire
		if first["method"] != "session/prompt" {
			t.Fatalf("cancel overtook prompt: %v", first)
		}
		if msg := <-wire; msg["method"] != "session/cancel" {
			t.Fatal(msg)
		}
		wait, stop := context.WithTimeout(t.Context(), 2*time.Second)
		defer stop()
		if err := s.WaitForFinish(wait); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("local stop settled an unanswered prompt: %v", err)
		}
		synctest.Wait()
		if err := s.Prompt(ctx, "premature", nil); err == nil {
			t.Fatal("accepted replacement while cancelled prompt was still outstanding")
		}
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "id": first["id"], "result": map[string]any{"stopReason": "cancelled"}}); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(ctx); !errors.Is(err, ErrACPTurnCanceled) {
			t.Fatal(err)
		}
		if err := s.Prompt(ctx, "replacement", nil); err != nil {
			t.Fatal(err)
		}
		second := <-wire
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "id": second["id"], "result": map[string]any{"stopReason": "end_turn"}}); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(ctx); err != nil {
			t.Fatal(err)
		}
	})
}

func TestACPAbortWriteFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, wire, peer := acpAbortPipe(t)
		first := <-wire
		s.stdin.Close()
		if err := s.Abort(t.Context()); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "id": first["id"], "result": map[string]any{"stopReason": "end_turn"}}); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestACPAbortNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, wire, peer := acpAbortPipe(t)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		prompt := <-wire
		if prompt["method"] != "session/prompt" {
			t.Fatal(prompt)
		}
		turn, _ := s.ActiveTurn()
		var terminal []string
		s.OnEvent(func(ev map[string]any) {
			switch ev["type"] {
			case "byspace_turn_canceled", "agent_end", "byspace_turn_failed":
				terminal = append(terminal, ev["type"].(string))
			}
		})
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "session/request_permission", "params": map[string]any{"sessionId": "sess", "toolCall": map[string]any{"toolCallId": "tool"}}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(s.PendingPermissions()) != 1 {
			t.Fatal("missing permission")
		}
		if err := s.Abort(ctx); err != nil {
			t.Errorf("Abort without a cancel reply: %v", err)
		}
		msg := <-wire
		if _, hasID := msg["id"]; hasID || msg["jsonrpc"] != "2.0" || msg["method"] != "session/cancel" || msg["params"].(map[string]any)["sessionId"] != "sess" {
			t.Fatalf("want cancel notification, got %v", msg)
		}
		reply := <-wire
		if reply["id"] != float64(7) || reply["result"].(map[string]any)["outcome"].(map[string]any)["outcome"] != "cancelled" || len(s.PendingPermissions()) != 0 {
			t.Fatal(reply)
		}
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "id": 8, "method": "session/request_permission", "params": map[string]any{"sessionId": "sess"}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(s.PendingPermissions()) != 0 {
			t.Fatal("late approval surfaced after stop")
		}
		if late := <-wire; late["id"] != float64(8) || late["result"].(map[string]any)["outcome"].(map[string]any)["outcome"] != "cancelled" {
			t.Fatal(late)
		}
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "sess", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "tail"}}}}); err != nil {
			t.Fatal(err)
		}
		if err := peer.Encode(map[string]any{"jsonrpc": "2.0", "id": prompt["id"], "result": map[string]any{"stopReason": "cancelled"}}); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(ctx); !errors.Is(err, ErrACPTurnCanceled) {
			t.Fatal(err)
		}
		synctest.Wait()
		rows := s.Timeline()
		if last := rows[len(rows)-1]; last.Item.Text != "tail" || last.TurnID != turn {
			t.Fatalf("old update lost turn identity: %+v", last)
		}
		if len(terminal) != 1 || terminal[0] != "byspace_turn_canceled" {
			t.Fatal(terminal)
		}
	})
}
