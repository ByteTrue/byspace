package providers

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/jsonl"
)

// Echo the wire messages so the parent can schedule lifecycle events at RPC boundaries.
func TestClaudeWithdrawalEcho(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_CLAUDE_ECHO") == "1" {
		_, _ = io.Copy(os.Stdout, os.Stdin)
		os.Exit(0)
	}
}

func claudeWithdrawalSession(t *testing.T) (context.Context, *ClaudeSession, <-chan map[string]any, func() map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	proc, err := jsonl.Start(jsonl.LaunchConfig{Command: os.Args[0], Args: []string{"-test.run=^TestClaudeWithdrawalEcho$"}, Env: append(os.Environ(), "BYSPACE_TEST_CLAUDE_ECHO=1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Close() })
	s := &ClaudeSession{proc: proc, providerMessageIDs: map[string]string{}, queuedMessages: map[string]bool{}}
	wire := make(chan map[string]any, 10)
	proc.OnEvent(func(ev map[string]any) { wire <- ev })
	next := func() map[string]any {
		select {
		case ev := <-wire:
			return ev
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}
	return ctx, s, wire, next
}

func TestClaudeResultAfterInterrupt(t *testing.T) {
	for _, tc := range []struct {
		name, start, stale string
		failure            bool
	}{
		{name: "abort before replacement starts", stale: "abort"},
		{name: "late local turn error", start: "started", stale: "turn"},
		{name: "late command error", start: "started", stale: "error"},
		{name: "late message success", start: "init", stale: "success"},
		{name: "replacement fails without init", failure: true},
		{name: "replacement succeeds without init"},
		{name: "replacement itself aborted", start: "started", failure: true},
		{name: "replacement aborted after init", start: "init", failure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, s, _, next := claudeWithdrawalSession(t)
			var events []map[string]any
			s.eventSubscribers = map[int]func(map[string]any){1: func(ev map[string]any) { events = append(events, ev) }}
			if err := s.Prompt(ctx, "A", nil); err != nil {
				t.Fatal(err)
			}
			a := next()["uuid"]
			oldTurn, _ := s.ActiveTurn()
			s.handleRawEvent(map[string]any{"type": "command_lifecycle", "command_uuid": a, "state": "started"})
			done := make(chan error, 1)
			go func() { done <- s.Abort(ctx) }()
			interrupt := next()
			if interrupt["request"].(map[string]any)["subtype"] != "interrupt" {
				t.Fatal(interrupt)
			}
			s.handleRawEvent(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": interrupt["request_id"]}})
			if err := <-done; err != nil || !sawEvent(events, "byspace_turn_canceled") {
				t.Fatalf("abort: %v events=%v", err, events)
			}
			if err := s.Prompt(ctx, "B", nil); err != nil {
				t.Fatal(err)
			}
			b := next()["uuid"].(string)
			turn, _ := s.ActiveTurn()
			switch tc.start {
			case "started":
				s.handleRawEvent(map[string]any{"type": "command_lifecycle", "command_uuid": b, "state": "started"})
			case "init":
				s.handleRawEvent(map[string]any{"type": "system", "subtype": "init"})
			}
			events = nil
			waiter := make(chan error, 1)
			s.finishWaiters = append(s.finishWaiters, waiter)
			if tc.stale != "" {
				late := map[string]any{"type": "result", "subtype": "error_during_execution", "session_id": "old", "total_cost_usd": 99.0, "usage": map[string]any{"input_tokens": 99.0}}
				switch tc.stale {
				case "abort":
					late["errors"] = []any{"Request was aborted."}
				case "turn":
					late["turnId"], late["result"] = oldTurn, "A failed"
				case "error":
					late["command_uuid"], late["result"] = a, "A failed"
				case "success":
					late["message_uuid"], late["subtype"], late["result"] = a, "success", "A text"
				}
				s.handleRawEvent(late)
				if id, _ := s.ActiveTurn(); id != turn || s.LastError() != "" || s.Usage(ctx) != nil || s.sessionID != "" || len(events) != 0 || len(s.Timeline()) != 2 || len(waiter) != 0 || s.queuedMessages[b] != (tc.start != "started") {
					t.Fatalf("late result changed B: turn=%q error=%q usage=%+v events=%v", id, s.LastError(), s.Usage(ctx), events)
				}
			}
			result := map[string]any{"type": "result", "uuid": "independent-result-id", "subtype": "success", "usage": map[string]any{"input_tokens": 7.0}}
			terminal := "agent_end"
			if tc.failure {
				terminal = "byspace_turn_failed"
				result["subtype"], result["result"] = "error_during_execution", "B failed"
				if tc.start != "" {
					result["errors"] = []any{"Request was aborted."}
					delete(result, "result")
				}
			}
			s.handleRawEvent(result)
			if s.Status() != "idle" || len(waiter) != 1 || !sawEvent(events, terminal) || (s.LastError() != "") != tc.failure || s.Usage(ctx) == nil || s.Usage(ctx).InputTokens != 7 {
				t.Fatalf("B not settled correctly: %v", events)
			}
		})
	}
}

func TestClaudeWithdrawal(t *testing.T) {
	for _, tc := range []struct {
		name           string
		queued, reject bool
		replaceAt      string
		interrupts     int
	}{
		{name: "main started", interrupts: 1},
		{name: "only queued", queued: true},
		{name: "withdrawal rejected", reject: true, interrupts: 1},
		{name: "main finished during withdrawal", replaceAt: "cancel_async_message"},
		{name: "main finished during interrupt", replaceAt: "interrupt", interrupts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, s, wire, next := claudeWithdrawalSession(t)
			if err := s.Prompt(ctx, "A", nil); err != nil {
				t.Fatal(err)
			}
			target := next()["uuid"]
			if !tc.queued {
				s.handleRawEvent(map[string]any{"type": "command_lifecycle", "command_uuid": target, "state": "started"})
				if err := s.Steer(ctx, "S", nil); err != nil {
					t.Fatal(err)
				}
				target = next()["uuid"]
			}
			done := make(chan error, 1)
			go func() { done <- s.Abort(ctx) }()
			var replacement string
			var withdrawals, interrupts int
			for {
				select {
				case ev := <-wire:
					if ev["type"] == "user" {
						continue
					}
					request := ev["request"].(map[string]any)
					response := map[string]any{"subtype": "success", "request_id": ev["request_id"]}
					switch request["subtype"] {
					case "cancel_async_message":
						withdrawals++
						if request["message_uuid"] != target {
							t.Fatalf("unexpected withdrawal %v", request)
						}
						response["response"] = map[string]any{"cancelled": true}
						if tc.reject {
							response["subtype"] = "error"
						}
					case "interrupt":
						interrupts++
					default:
						t.Fatalf("unexpected control %v", request)
					}
					if request["subtype"] == tc.replaceAt {
						s.handleRawEvent(map[string]any{"type": "result", "subtype": "success"})
						if err := s.Prompt(ctx, "B", nil); err != nil {
							t.Fatal(err)
						}
						replacement, _ = s.ActiveTurn()
					}
					s.handleRawEvent(map[string]any{"type": "control_response", "response": response})
				case err := <-done:
					if tc.reject {
						if err == nil || !s.queuedMessages[target.(string)] || s.Status() != "running" {
							t.Errorf("failed withdrawal after interrupt: err=%v queue=%v status=%s", err, s.queuedMessages, s.Status())
						}
						if withdrawals != 1 || interrupts != 1 {
							t.Fatalf("withdrawals=%d interrupts=%d", withdrawals, interrupts)
						}
						return
					}
					if err != nil || withdrawals != 1 || interrupts != tc.interrupts {
						t.Errorf("abort=%v withdrawals=%d interrupts=%d, want 1 withdrawal and %d interrupts", err, withdrawals, interrupts, tc.interrupts)
					}
					if id, _ := s.ActiveTurn(); id != replacement || (tc.replaceAt != "" && id == "") {
						t.Errorf("active turn=%q, want replacement %q", id, replacement)
					}
					return
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
		})
	}
}
