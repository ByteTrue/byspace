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
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			proc, err := jsonl.Start(jsonl.LaunchConfig{Command: os.Args[0], Args: []string{"-test.run=^TestClaudeWithdrawalEcho$"}, Env: append(os.Environ(), "BYSPACE_TEST_CLAUDE_ECHO=1")})
			if err != nil {
				t.Fatal(err)
			}
			defer proc.Close()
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
