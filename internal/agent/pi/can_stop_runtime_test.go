package pi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// The probe runs against a live JSONL peer: the test binary stands in for pi and answers the two
// requests the probe makes, so the test needs neither a real pi nor a shell script.
func TestCanStopRuntimeHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_PI_CAN_STOP_HELPER") != "1" {
		t.Skip("helper process")
	}
	state := os.Getenv("BYSPACE_PI_CAN_STOP_STATE")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == "" {
			continue
		}
		switch req.Type {
		case "prompt":
			if os.Getenv("BYSPACE_PI_REFUSE") == "prompt" {
				fmt.Printf(`{"type":"response","id":%q,"command":"prompt","success":false,"error":"prompt refused"}`+"\n", req.ID)
				continue
			}
			fmt.Println(`{"type":"agent_start"}`)
			fmt.Println(`{"type":"agent_end","willRetry":false}`)
			fmt.Println(`{"type":"agent_settled","aborted":false}`)
			fmt.Printf(`{"type":"response","id":%q,"command":"prompt","success":true,"data":{"invoked":true}}`+"\n", req.ID)
		case "get_state":
			if state == "fail" {
				fmt.Printf(`{"type":"response","id":%q,"command":"get_state","success":false,"error":"pi is unhappy"}`+"\n", req.ID)
				continue
			}
			fmt.Printf(`{"type":"response","id":%q,"command":"get_state","success":true,"data":%s}`+"\n", req.ID, state)
		case "extension_ui_response":
			fmt.Println(scanner.Text()) // Echo the exact frame for the test subscriber.
		case "clear_queue", "abort":
			if req.Type == "abort" && os.Getenv("BYSPACE_PI_FAIL_BEFORE_REPLY") == "1" {
				fmt.Println(`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"model failed"}}`)
				fmt.Println(`{"type":"agent_end","willRetry":false}`)
				fmt.Println(`{"type":"agent_settled","aborted":false}`)
			}
			fmt.Printf(`{"type":"response","id":%q,"command":%q,"success":%t,"error":"stop refused"}`+"\n", req.ID, req.Type, req.Type != os.Getenv("BYSPACE_PI_REFUSE"))
		case "get_commands":
			fmt.Printf(`{"type":"response","id":%q,"command":"get_commands","success":true,"data":{"commands":[]}}`+"\n", req.ID)
		default:
			fmt.Printf(`{"type":"response","id":%q,"command":%q,"success":false,"error":"unexpected request"}`+"\n", req.ID, req.Type)
		}
	}
}

func probeSession(t *testing.T, state string) *Session {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s, err := StartSession(LaunchOptions{
		Command:   binary,
		Args:      []string{"-test.run=^TestCanStopRuntimeHelperProcess$", "--"},
		Cwd:       t.TempDir(),
		NoSession: true,
		Env:       append(os.Environ(), "BYSPACE_PI_CAN_STOP_HELPER=1", "BYSPACE_PI_CAN_STOP_STATE="+state),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// The safety probe is the provider's own answer to "may the daemon stop this runtime now?". It
// must refuse while pi is streaming, compacting, holding a queued message or running a background
// terminal, and it must say yes once the runtime is gone — a dead runtime is nothing to protect.
func TestCanStopRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("idle provider with no background work is stoppable", func(t *testing.T) {
		s := probeSession(t, `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`)
		stoppable, err := s.CanStopRuntime(ctx)
		if err != nil || !stoppable {
			t.Fatalf("CanStopRuntime = %t, %v; want true, nil", stoppable, err)
		}
	})

	for name, state := range map[string]string{
		"streaming":        `{"isStreaming":true}`,
		"compacting":       `{"isCompacting":true}`,
		"a queued message": `{"pendingMessageCount":2}`,
	} {
		t.Run(name+" keeps the runtime", func(t *testing.T) {
			s := probeSession(t, state)
			stoppable, err := s.CanStopRuntime(ctx)
			if err != nil || stoppable {
				t.Fatalf("CanStopRuntime = %t, %v; want false, nil", stoppable, err)
			}
		})
	}

	for name, markPending := range map[string]func(*Session){
		"pending permission":     func(s *Session) { s.pendingPermissions["permission-1"] = map[string]any{"toolName": "bash"} },
		"pending rewind command": func(s *Session) { s.commandWaiters["rewind-1"] = make(chan commandResult, 1) },
		"pending prompt":         func(s *Session) { s.pendingPromptID = "prompt-1" },
		"active compaction":      func(s *Session) { s.activeCompactionID = 0; s.timeline = []TimelineEntry{{}} },
	} {
		t.Run(name+" keeps the runtime", func(t *testing.T) {
			s := probeSession(t, `{}`)
			s.mu.Lock()
			markPending(s)
			s.mu.Unlock()
			stoppable, err := s.CanStopRuntime(ctx)
			if err != nil || stoppable {
				t.Fatalf("CanStopRuntime = %t, %v; want false, nil", stoppable, err)
			}
		})
	}

	t.Run("a background terminal keeps the runtime", func(t *testing.T) {
		s := probeSession(t, `{}`)
		s.applyBackgroundTerminalStatusLocked(`[{"id":"t1","command":"npm run dev","status":"running"}]`)
		stoppable, err := s.CanStopRuntime(ctx)
		if err != nil || stoppable {
			t.Fatalf("CanStopRuntime = %t, %v; want false, nil", stoppable, err)
		}
	})

	t.Run("an exited runtime is stoppable without asking the provider", func(t *testing.T) {
		s := &Session{status: "closed"}
		stoppable, err := s.CanStopRuntime(ctx)
		if err != nil || !stoppable {
			t.Fatalf("CanStopRuntime = %t, %v; want true, nil", stoppable, err)
		}
	})

	t.Run("a provider error fails the probe", func(t *testing.T) {
		s := probeSession(t, "fail")
		stoppable, err := s.CanStopRuntime(ctx)
		if err == nil || stoppable {
			t.Fatalf("CanStopRuntime = %t, %v; want false and an error", stoppable, err)
		}
	})
}

func TestSettledPromptReleasesRuntimeStopProbe(t *testing.T) {
	for _, outcome := range []string{"completed", "refused"} {
		t.Run(outcome, func(t *testing.T) {
			if outcome == "refused" {
				t.Setenv("BYSPACE_PI_REFUSE", "prompt")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s := probeSession(t, `{"isStreaming":false,"isCompacting":false,"pendingMessageCount":0}`)
			settled := make(chan string, 1)
			unsubscribe := s.OnEvent(func(event map[string]any) {
				switch event["type"] {
				case "byspace_turn_completed", "byspace_turn_failed":
					settled <- event["type"].(string)
				}
			})
			defer unsubscribe()
			if err := s.Prompt(ctx, "turn", nil); err != nil {
				t.Fatal(err)
			}
			select {
			case event := <-settled:
				if (event == "byspace_turn_failed") != (outcome == "refused") {
					t.Fatalf("got %s", event)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if ok, err := s.CanStopRuntime(ctx); err != nil || !ok {
				t.Fatalf("idle session after %s prompt: stoppable=%t error=%v", outcome, ok, err)
			}
		})
	}
}
