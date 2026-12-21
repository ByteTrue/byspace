package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"
)

// This subprocess speaks the pinned MSP view contract, not item-history pagination.
func runMuseRecoveryHelper() {
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	scenario := os.Getenv("BYSPACE_MUSE_RECOVERY_SCENARIO")
	turn := 0
	commandID := ""
	var delayedStartID any
	var pendingSkillID any
	blockedPage := false
	silenceReads := 0
	viewReads := 0
	for scanner.Scan() {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		result := any(map[string]any{})
		var notifications []any
		switch req.Method {
		case "initialize":
			result = map[string]any{"schema": map[string]any{"fingerprint": "test"}}
		case "session/start", "session/resume":
			pending := []any{}
			if scenario == "pending-startup" {
				pending = []any{map[string]any{"kind": "approval", "approvalId": "approval-snapshot", "viewCursor": "older"}, map[string]any{"kind": "userInput", "viewCursor": "older"}}
			}
			viewCursor := "initial"
			if scenario == "empty-cursor" {
				viewCursor = ""
			}
			result = map[string]any{"session": map[string]any{"sessionId": "recovery-session"}, "viewCursor": viewCursor, "pendingRequests": pending, "history": map[string]any{"mode": "inline", "items": []any{}}}
		case "approval/listPending":
			if req.Params["sessionId"] != "recovery-session" {
				return
			}
			result = map[string]any{"approvals": []any{map[string]any{"approvalId": "approval-snapshot", "toolName": "shell", "availableChoices": []any{}, "subject": map[string]any{"kind": "shell"}}}, "userInputs": []any{map[string]any{"userInputId": "question-snapshot", "toolName": "ask_user", "questions": []any{}}}}
		case "turn/start":
			turn++
			commandID = museString(req.Params["commandId"])
			turnID := fmt.Sprintf("turn-%d", turn)
			result = map[string]any{"turnId": turnID, "disposition": "started", "commandId": commandID}
			if scenario == "early-gap" {
				delayedStartID = req.ID
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "view/gap", "params": map[string]any{"sessionId": "recovery-session", "after": "initial", "next": "page-two"}})
				continue
			}
			if scenario == "gap" {
				notifications = []any{
					museRecoveryEvent("item/delta", fmt.Sprintf("live-%d", turn), map[string]any{"itemId": "answer", "field": "text", "delta": " live"}),
					museRecoveryEvent("view/gap", "", map[string]any{"after": "initial", "next": "page-two"}),
				}
			}
		case "skill/list":
			if scenario == "cycle" && viewReads != 1 {
				return
			}
			if scenario == "shutdown" && turn > 0 && !blockedPage {
				pendingSkillID = req.ID
				continue
			}
			if scenario == "silence" && silenceReads != turn+1 {
				return
			}
		case "view/page":
			viewReads++
			if scenario == "cycle" {
				result = map[string]any{"events": []any{}, "nextCursor": "initial"}
				break
			}
			if req.Params["sessionId"] != "recovery-session" || req.Params["direction"] != "forward" || req.Params["limit"] != float64(1000) {
				return
			}
			if scenario == "pending-startup" {
				result = map[string]any{"events": []any{}, "nextCursor": nil}
				break
			}
			if scenario == "malformed" {
				result = map[string]any{"events": []any{museRecoveryEvent("userInput/requested", "malformed-question", map[string]any{"userInputId": "malformed", "questions": []any{}})}}
				break
			}
			if scenario == "shutdown" && turn > 0 {
				blockedPage = true
				if pendingSkillID != nil {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": pendingSkillID, "result": map[string]any{}})
					pendingSkillID = nil
				}
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "userInput/requested", "params": map[string]any{"sessionId": "recovery-session", "userInputId": "late-question", "viewCursor": "late-question", "questions": []any{}}})
				continue
			}
			if scenario == "disconnect" && turn > 0 {
				return
			}
			if scenario == "early-gap" && turn > 0 && req.Params["cursor"] == "initial" {
				result = map[string]any{"events": []any{
					museRecoveryEvent("turn/started", "historical-start", map[string]any{"turnId": "historical"}),
					museRecoveryEvent("turn/completed", "historical-end", map[string]any{"turnId": "historical"}),
				}, "nextCursor": "page-two"}
				break
			}
			if scenario == "partial-failure" && turn > 0 {
				silenceReads++
				switch silenceReads {
				case 1:
					if req.Params["cursor"] != "approval" {
						return
					}
					result = map[string]any{"events": []any{museRecoveryEvent("item/delta", "partial-delta", map[string]any{"itemId": "answer", "delta": " repaired"})}, "nextCursor": "resume-page"}
				case 2:
					if req.Params["cursor"] != "resume-page" {
						return
					}
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "page unavailable"}})
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/contextUsage", "params": map[string]any{"sessionId": "recovery-session", "viewCursor": "live-after-error", "usedTokens": 12}})
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "view/gap", "params": map[string]any{"sessionId": "recovery-session", "after": "live-after-error", "next": "later"}})
					continue
				case 3:
					if req.Params["cursor"] != "resume-page" {
						return
					}
					result = map[string]any{"events": []any{museRecoveryEvent("turn/completed", "partial-terminal", map[string]any{"turnId": "turn-1", "commandId": commandID})}, "nextCursor": nil}
				case 4:
					if req.Params["cursor"] != "live-after-error" {
						return
					}
					result = map[string]any{"events": []any{}, "nextCursor": nil}
				default:
					return
				}
				break
			}
			if scenario == "silence" && turn > 0 {
				expected := "approval"
				if turn > 1 {
					expected = fmt.Sprintf("terminal-turn-%d", turn-1)
				}
				if req.Params["cursor"] != expected {
					return
				}
				silenceReads++
				if silenceReads == 1 {
					// A transient page error must neither settle the turn nor disable repair.
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "temporarily unavailable"}})
					continue
				}
				foreign := museRecoveryEvent("turn/completed", "foreign-cursor", map[string]any{"turnId": fmt.Sprintf("turn-%d", turn), "commandId": commandID})
				foreign["params"].(map[string]any)["sessionId"] = "another-session"
				projected := museRecoveryEvent("session/contextUsage", "child-cursor", map[string]any{"subagentOrigin": "child", "usedTokens": 42})
				result = map[string]any{"events": []any{foreign, museRecoveryEvent("turn/completed", fmt.Sprintf("terminal-turn-%d", turn), map[string]any{"turnId": fmt.Sprintf("turn-%d", turn), "commandId": commandID, "terminal": "completed"}), projected}, "nextCursor": nil}
				break
			}
			switch req.Params["cursor"] {
			case "initial":
				result = map[string]any{"events": []any{
					museRecoveryEvent("item/started", "item", map[string]any{"item": map[string]any{"itemId": "answer", "kind": "agentMessage", "revision": 1, "text": "Recovered"}}),
					museRecoveryEvent("item/delta", "delta", map[string]any{"itemId": "answer", "field": "text", "delta": " once"}),
				}, "nextCursor": "page-two"}
			case "page-two":
				events := []any{
					museRecoveryEvent("userInput/requested", "question", map[string]any{"userInputId": "question-1", "toolName": "ask_user", "questions": []any{}}),
					museRecoveryEvent("approval/requested", "approval", map[string]any{"approvalId": "approval-1", "toolName": "shell", "availableChoices": []any{}, "subject": map[string]any{"kind": "shell"}}),
				}
				if turn > 0 {
					turnID := fmt.Sprintf("turn-%d", turn)
					terminal := map[string]any{"turnId": turnID, "commandId": commandID, "terminal": "failed", "error": map[string]any{"kind": "providerFailure", "message": "recovered failure"}}
					if os.Getenv("BYSPACE_MUSE_RECOVERY_TERMINAL") == "cancelled" {
						terminal = map[string]any{"turnId": turnID, "commandId": commandID, "terminal": "cancelled"}
					}
					events = append(events,
						museRecoveryEvent("turn/started", "current-start-"+turnID, map[string]any{"turnId": turnID, "commandId": commandID}),
						museRecoveryEvent("item/delta", fmt.Sprintf("live-%d", turn), map[string]any{"itemId": "answer", "field": "text", "delta": " live"}),
						museRecoveryEvent("userInput/requested", "new-question-"+turnID, map[string]any{"turnId": turnID, "userInputId": "question-1", "toolName": "ask_user", "questions": []any{}}),
						museRecoveryEvent("userInput/settled", "old-settlement-"+turnID, map[string]any{"turnId": "old-turn", "userInputId": "question-1"}),
						museRecoveryEvent("turn/completed", "old-terminal-"+turnID, map[string]any{"turnId": "old-turn", "commandId": commandID}),
						museRecoveryEvent("approval/requested", "new-approval-"+turnID, map[string]any{"turnId": turnID, "approvalId": "approval-1", "toolName": "shell", "availableChoices": []any{}, "subject": map[string]any{"kind": "shell"}}),
						museRecoveryEvent("approval/resolved", "old-approval-"+turnID, map[string]any{"turnId": "old-turn", "approvalId": "approval-1"}),
						museRecoveryEvent("turn/completed", "terminal-"+turnID, terminal),
					)
				}
				result = map[string]any{"events": events, "nextCursor": nil}
			case "approval":
				result = map[string]any{"events": []any{}, "nextCursor": nil}
			default:
				return
			}
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		for _, notification := range notifications {
			event := notification.(map[string]any)
			event["jsonrpc"] = "2.0"
			_ = encoder.Encode(event)
		}
		if delayedStartID != nil && req.Method == "view/page" && req.Params["cursor"] == "page-two" {
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": delayedStartID, "result": map[string]any{"turnId": "turn-1", "commandId": commandID, "disposition": "started"}})
			delayedStartID = nil
		}
	}
}

func museRecoveryEvent(method, cursor string, params map[string]any) map[string]any {
	params["sessionId"] = "recovery-session"
	params["viewCursor"] = cursor
	return map[string]any{"method": method, "params": params}
}

func startMuseRecoveryTest(t *testing.T, options ...string) *MuseSession {
	t.Helper()
	return startMuseRecoveryHandle(t, "", options...)
}

func startMuseRecoveryHandle(t *testing.T, handle string, options ...string) *MuseSession {
	t.Helper()
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_RECOVERY_HELPER=1")
	env = append(env, options...)
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, SessionHandle: handle}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestMuseViewRecoveryPagesStartupNotifications(t *testing.T) {
	for _, handle := range []string{"", "saved-session"} {
		t.Run("handle="+handle, func(t *testing.T) {
			s := startMuseRecoveryHandle(t, handle)
			rows := s.Timeline()
			if len(rows) != 1 || rows[0].Item.Text != "Recovered once" {
				t.Fatalf("recovered timeline = %+v", rows)
			}
			pending := s.PendingPermissions()
			if len(pending) != 2 {
				t.Fatalf("recovered pending requests = %+v", pending)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if _, err := s.GetCommands(ctx); err != nil {
				t.Fatal(err)
			}

		})
	}
}

func TestMuseViewSilenceRecoveryRearmsAfterFailureAndNextTurn(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=silence")
	s.notificationMu.Lock()
	s.recoverySilence = 10 * time.Millisecond
	s.notificationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for turn := 1; turn <= 2; turn++ {
		if err := s.Prompt(ctx, "work", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(ctx); err != nil {
			t.Fatalf("turn %d: %v", turn, err)
		}
		if _, err := s.GetCommands(ctx); err != nil {
			t.Fatalf("unexpected repair count/cursor: %v", err)
		}
	}
}

func TestMuseViewRecoveryStopsRepeatedPageCursor(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=cycle")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.GetCommands(ctx); err != nil {
		t.Fatalf("non-progressing cursor was requested again: %v", err)
	}
}

func TestMuseViewRecoveryResumesFailedPageDespiteNewLiveCursor(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=partial-failure")
	s.notificationMu.Lock()
	s.recoverySilence = 10 * time.Millisecond
	s.notificationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "work", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	if rows := s.Timeline(); rows[0].Item.Text != "Recovered once repaired" {
		t.Fatalf("partial page replayed: %+v", rows)
	}
}

func TestMuseViewRecoveryRequiresStartupCursor(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_RECOVERY_HELPER=1", "BYSPACE_MUSE_RECOVERY_SCENARIO=empty-cursor")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env}, os.Args[0], []string{"-test.run=^$"})
	if s != nil {
		defer s.Close()
	}
	if err == nil {
		t.Fatal("startup accepted an unwatchable view")
	}
}

func TestMuseViewRecoveryRestoresPendingPointersBeforeSuffix(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=pending-startup")
	pending := s.PendingPermissions()
	if len(pending) != 2 {
		t.Fatalf("pending pointer snapshot = %+v", pending)
	}
	ids := map[string]bool{}
	for _, request := range pending {
		ids[museString(request["id"])] = true
	}
	if !ids["question-snapshot"] || !ids["approval-snapshot"] {
		t.Fatalf("pending identities = %+v", pending)
	}
}

func TestMuseViewRecoveryRejectsMalformedPageWithoutPartialProjection(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=malformed")
	if pending := s.PendingPermissions(); len(pending) != 0 {
		t.Fatalf("malformed page partially applied: %+v", pending)
	}
}

func TestMuseViewRecoveryDisconnectFailsActiveTurn(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=disconnect")
	s.notificationMu.Lock()
	s.recoverySilence = 10 * time.Millisecond
	s.notificationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "work", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(ctx); err == nil {
		t.Fatal("disconnected repair succeeded")
	}
	if s.Status() != "closed" {
		t.Fatalf("disconnect status = %s", s.Status())
	}
}

func TestMuseViewRecoveryCloseCancelsPendingPageAndDiscardsBufferedEvents(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=shutdown")
	s.notificationMu.Lock()
	s.recoverySilence = 10 * time.Millisecond
	s.notificationMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "work", nil); err != nil {
		t.Fatal(err)
	}
	// The fixture releases this barrier only once its deliberately unanswered page is in flight.
	if _, err := s.GetCommands(ctx); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("close did not cancel view recovery")
	}
	if err := s.WaitForFinish(ctx); err == nil {
		t.Fatal("closed turn succeeded")
	}
	if pending := s.PendingPermissions(); len(pending) != 2 {
		t.Fatalf("post-close event applied: %+v", pending)
	}
}

func TestMuseViewRecoveryIgnoresHistoricalTurnBeforeStartAcknowledgement(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=early-gap")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "work", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(ctx); err == nil || err.Error() != "recovered failure" {
		t.Fatalf("historical turn settled new prompt: %v", err)
	}
}

func TestMuseViewRecoveryReportsCancellation(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=gap", "BYSPACE_MUSE_RECOVERY_TERMINAL=cancelled")
	canceled := make(chan map[string]any, 2)
	unsubscribe := s.OnEvent(func(event map[string]any) {
		if event["type"] == "byspace_turn_canceled" {
			canceled <- event
		}
	})
	defer unsubscribe()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for turn := 1; turn <= 2; turn++ {
		if err := s.Prompt(ctx, "work", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case event := <-canceled:
			if event["turnId"] != fmt.Sprintf("turn-%d", turn) {
				t.Fatalf("wrong canceled turn: %+v", event)
			}
		case <-ctx.Done():
			t.Fatal("recovered cancellation not published")
		}
	}
}

func TestMuseViewGapRecoversOutcomeWithoutDuplicatingOrSettlingNewTurn(t *testing.T) {
	s := startMuseRecoveryTest(t, "BYSPACE_MUSE_RECOVERY_SCENARIO=gap")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for turn := 1; turn <= 2; turn++ {
		if err := s.Prompt(ctx, "work", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(ctx); err == nil || err.Error() != "recovered failure" {
			t.Fatalf("turn %d outcome = %v", turn, err)
		}
		pending := s.PendingPermissions()
		if len(pending) != 2 {
			t.Fatalf("stale settlement removed new turn request: %+v", pending)
		}
	}
	rows := s.Timeline()
	if rows[0].Item.Text != "Recovered once live live" {
		t.Fatalf("duplicated/missing deltas: %+v", rows)
	}
}
