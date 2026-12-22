package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

func TestIdleNativePeer(t *testing.T) { idlenative.Run() }

type nativeIdleProber interface {
	CanStopRuntime(context.Context) (bool, error)
}

func requireNativeIdle(t *testing.T, session ManagedSession, want bool) {
	t.Helper()
	probe, ok := session.(nativeIdleProber)
	if !ok {
		t.Fatal("native session does not expose a safe-stop probe")
	}
	got, err := probe.CanStopRuntime(t.Context())
	if err != nil || got != want {
		t.Fatalf("safe stop = %t, %v; want %t, nil", got, err, want)
	}
}

func startIdleOMP(t *testing.T, noSession bool) (*OMPManagedSession, string) {
	t.Helper()
	exe, args, env, control := idlenative.Launch(t, "omp")
	session, err := StartOMPSession(LaunchConfig{Provider: "omp", Cwd: t.TempDir(), Env: env, NoSession: noSession}, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, control
}

func startIdleACP(t *testing.T, capabilities map[string]any) (*ACPSession, string) {
	t.Helper()
	exe, args, env, control := idlenative.Launch(t, "acp")
	idlenative.Write(t, control, idlenative.Control{State: capabilities})
	session, err := StartACPSession(LaunchConfig{Provider: "fixture-acp", Cwd: t.TempDir(), Env: env}, ProviderSpec{ID: "fixture-acp", Binary: exe, DefaultArgs: args}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, control
}

func TestACPIdleRestoreIdentity(t *testing.T) {
	for _, returned := range []any{nil, "", "different-session", " ", 42} {
		t.Run(fmt.Sprint(returned), func(t *testing.T) {
			exe, args, env, control := idlenative.Launch(t, "acp")
			idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}, LoadSessionID: returned, NullLoadResult: returned == nil})
			session, err := StartACPSession(LaunchConfig{Provider: "fixture-acp", Cwd: t.TempDir(), Env: env, SessionHandle: "owned-session"}, ProviderSpec{ID: "fixture-acp", Binary: exe, DefaultArgs: args}, "")
			if err == nil {
				_ = session.Close()
				t.Fatal("accepted changed ACP restoration identity")
			}
		})
	}
	// ACP load responses normally omit sessionId; the requested id remains authoritative.
	exe, args, env, control := idlenative.Launch(t, "acp")
	// Explicitly advertise load support, without adding a nonstandard returned id.
	idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}})
	session, err := StartACPSession(LaunchConfig{Provider: "fixture-acp", Cwd: t.TempDir(), Env: env, SessionHandle: "owned-session"}, ProviderSpec{ID: "fixture-acp", Binary: exe, DefaultArgs: args}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	state, err := session.GetState(t.Context())
	if err != nil || state.SessionID != "owned-session" {
		t.Fatalf("restored state = %+v, %v", state, err)
	}
	requireNativeIdle(t, session, true)
}

func TestACPIdleNativeResumability(t *testing.T) {
	session, _ := startIdleACP(t, map[string]any{"loadSession": true})
	requireNativeIdle(t, session, true)
	unresumable, _ := startIdleACP(t, map[string]any{})
	requireNativeIdle(t, unresumable, false)
}

func TestOMPIdleNativeSettlement(t *testing.T) {
	session, control := startIdleOMP(t, false)
	state := idlenative.Settled()
	state["hasPendingAsyncWork"] = true
	idlenative.Write(t, control, idlenative.Control{State: state})
	requireNativeIdle(t, session, false)
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled()})
	requireNativeIdle(t, session, true)
}

func TestOMPIdleRequiresCompleteNativeState(t *testing.T) {
	session, control := startIdleOMP(t, false)
	cases := []struct {
		name, key string
		value     any
		omit      bool
	}{
		{"not settled", "isSettled", false, false},
		{"missing settlement", "isSettled", nil, true},
		{"malformed settlement", "isSettled", "true", false},
		{"async work", "hasPendingAsyncWork", true, false},
		{"missing async inventory", "hasPendingAsyncWork", nil, true},
		{"streaming", "isStreaming", true, false},
		{"missing streaming", "isStreaming", nil, true},
		{"compaction", "isCompacting", true, false},
		{"missing compaction", "isCompacting", nil, true},
		{"queued message", "queuedMessageCount", 1, false},
		{"missing queue", "queuedMessageCount", nil, true},
		{"malformed queue", "queuedMessageCount", "0", false},
		{"negative queue", "queuedMessageCount", -1, false},
		{"fractional queue", "queuedMessageCount", 0.1, false},
		{"missing session", "sessionId", nil, true},
		{"empty session", "sessionId", "", false},
		{"missing persistence", "sessionFile", nil, true},
		{"empty persistence", "sessionFile", "", false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			state := idlenative.Settled()
			if tt.omit {
				delete(state, tt.key)
			} else {
				state[tt.key] = tt.value
			}
			idlenative.Write(t, control, idlenative.Control{State: state})
			requireNativeIdle(t, session, false)
		})
	}
	ephemeral, _ := startIdleOMP(t, true)
	requireNativeIdle(t, ephemeral, false)
}

func ompIdleEvents(t *testing.T, s *OMPManagedSession, control string, events ...map[string]any) {
	t.Helper()
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Events: events})
	if _, err := s.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled()})
}

func TestOMPIdleRetainsLocalWorkDespiteSettledNativeState(t *testing.T) {
	for _, kind := range []string{"question", "tool", "child", "background", "malformed background", "deferred result"} {
		t.Run(kind, func(t *testing.T) {
			s, control := startIdleOMP(t, false)
			var busy, settled map[string]any
			switch kind {
			case "question":
				busy = map[string]any{"type": "extension_ui_request", "id": "question", "method": "confirm", "title": "Continue?"}
				settled = map[string]any{"type": "extension_ui_request", "method": "cancel", "targetId": "question"}
			case "tool":
				busy = map[string]any{"type": "tool_execution_start", "toolCallId": "tool", "toolName": "read", "args": map[string]any{}}
				settled = map[string]any{"type": "tool_execution_end", "toolCallId": "tool", "toolName": "read", "result": map[string]any{"content": []any{}}}
			case "child":
				busy = map[string]any{"type": "subagent_lifecycle", "payload": map[string]any{"id": "child", "status": "running"}}
				settled = map[string]any{"type": "subagent_lifecycle", "payload": map[string]any{"id": "child", "status": "completed"}}
			case "background", "malformed background":
				raw := `{"v":1,"jobs":[{"id":"job","type":"future-kind","label":"work"}]}`
				if kind == "malformed background" {
					raw = `{"v":1,"jobs":[null]}`
				}
				busy = map[string]any{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": raw}
				settled = map[string]any{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": `{"v":1,"jobs":[]}`}
			case "deferred result":
				busy = map[string]any{"type": "prompt_result", "id": "not-yet-admitted", "status": "success"}
			}
			ompIdleEvents(t, s, control, busy)
			requireNativeIdle(t, s, false)
			if settled != nil {
				ompIdleEvents(t, s, control, settled)
				requireNativeIdle(t, s, true)
			}
		})
	}
}

func TestOMPIdleIgnoresUnchangedBackgroundStatus(t *testing.T) {
	s, _ := startIdleOMP(t, false)
	if _, err := s.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	event := map[string]any{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": `{"v":1,"jobs":[]}`}
	delivered := 0
	stop := s.OnEvent(func(event map[string]any) {
		if event["type"] == "background_work" {
			delivered++
		}
	})
	defer stop()
	s.handleEvent(event)
	revision, quiet := s.idleActivity.snapshot()
	if !quiet || delivered != 1 {
		t.Fatalf("initial background status: quiet=%t delivered=%d", quiet, delivered)
	}
	s.handleEvent(event)
	after, quiet := s.idleActivity.snapshot()
	if !quiet || after != revision || delivered != 1 {
		t.Fatalf("unchanged background status renewed activity: revision %d -> %d, delivered=%d", revision, after, delivered)
	}
	requireNativeIdle(t, s, true)
}

func TestOMPIdleRetainsConcurrentPermissionAndQuestion(t *testing.T) {
	state := idlenative.Settled()
	state["queuedMessageCount"] = float64(0)
	transport := &ompTestTransport{sends: make(chan map[string]any, 2), response: state}
	s := &OMPManagedSession{
		transport: transport, providerID: "omp", status: "idle",
		pendingPermissions: map[string]map[string]any{},
		subs:               map[int]func(map[string]any){},
		timeline:           []sdk.TimelineEntry{},
		frames:             sdk.NewStreamFrames(nil),
		toolIndex:          map[string]int{},
		toolArgs:           map[string]any{},
		activeTextIdx:      -1, activeThinkIdx: -1,
	}
	s.handleEvent(map[string]any{
		"type": "extension_ui_request", "id": "approval-1", "method": "select",
		"title": "Allow tool: exec", "toolName": "exec", "toolInput": map[string]any{"cmd": "pwd"},
		"options": []any{"Approve Once", "Deny"},
	})
	s.handleEvent(map[string]any{
		"type": "extension_ui_request", "id": "question-1", "method": "select",
		"title": "Choose", "options": []any{"A", "B"},
	})
	if pending := s.PendingPermissions(); len(pending) != 2 {
		t.Fatalf("concurrent pending interactions = %v", pending)
	}
	if err := s.RespondToPermission("approval-1", map[string]any{"behavior": "allow"}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["type"] != "extension_ui_response" || wire["id"] != "approval-1" || wire["value"] != "Approve Once" {
		t.Fatalf("approval response = %#v", wire)
	}
	remaining := s.PendingPermissions()
	if len(remaining) != 1 || remaining[0]["id"] != "question-1" || s.ompLocallySettled() {
		t.Fatalf("resolving the approval changed the question or settled idle: %v", remaining)
	}
	if err := s.RespondToPermission("question-1", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Response": "A"}}}); err != nil {
		t.Fatal(err)
	}
	if wire := <-transport.sends; wire["type"] != "extension_ui_response" || wire["id"] != "question-1" || wire["value"] != "A" {
		t.Fatalf("question response = %#v", wire)
	}
	if pending := s.PendingPermissions(); len(pending) != 0 || !s.ompLocallySettled() {
		t.Fatalf("resolved interactions kept runtime busy: %v", pending)
	}
	requireNativeIdle(t, s, true)
}

func TestNativeIdleRejectsPeerReplacement(t *testing.T) {
	for _, protocol := range []string{"omp", "acp"} {
		t.Run(protocol, func(t *testing.T) {
			exe, args, env, control := idlenative.Launch(t, protocol)
			cwd := t.TempDir()
			handle, id := filepath.Join(cwd, "owned.jsonl"), "owned-id"
			state := idlenative.Settled()
			if protocol == "acp" {
				handle, state = id, map[string]any{"loadSession": true}
			}
			env = idlenative.WithConversation(t, env, filepath.Join(cwd, "native-store.json"), handle, id, []idlenative.Message{{Role: "user", Text: "prior conversation"}})
			idlenative.Write(t, control, idlenative.Control{State: state, ReplaceSession: true})
			cfg := LaunchConfig{Provider: protocol, Cwd: cwd, Env: env, SessionHandle: handle}
			if protocol == "acp" {
				session, err := StartACPSession(cfg, ProviderSpec{ID: protocol, Binary: exe, DefaultArgs: args}, "")
				if err == nil {
					_ = session.Close()
					t.Fatal("ACP accepted a fresh session in place of the requested one")
				}
				return
			}
			session, err := StartOMPSession(cfg, exe, args)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			if err := session.LoadNativeHistory(t.Context()); err == nil {
				t.Fatal("OMP accepted history from a fresh replacement")
			}
			requireNativeIdle(t, session, false)
		})
	}
}

func TestOMPIdleRejectsStableForeignSession(t *testing.T) {
	exe, args, env, control := idlenative.Launch(t, "omp")
	session, err := StartOMPSession(LaunchConfig{Provider: "omp", Cwd: t.TempDir(), Env: env, SessionHandle: "owned-session.jsonl"}, exe, args)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled()})
	requireNativeIdle(t, session, false)
	if _, err := session.GetState(t.Context()); err == nil {
		t.Fatal("foreign native state was accepted for persistence")
	}
}

func TestOMPIdleRejectsStableChangedID(t *testing.T) {
	session, control := startIdleOMP(t, false)
	if _, err := session.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	state := idlenative.Settled()
	state["sessionId"] = "different-id-at-same-file"
	idlenative.Write(t, control, idlenative.Control{State: state})
	requireNativeIdle(t, session, false)
	if _, err := session.GetState(t.Context()); err == nil {
		t.Fatal("changed session id was accepted for persistence")
	}
}

func TestOMPIdleRejectsChangingNativeIdentity(t *testing.T) {
	s, path := startIdleOMP(t, false)
	first, second := idlenative.Settled(), idlenative.Settled()
	second["sessionId"] = "replacement-session"
	idlenative.Write(t, path, idlenative.Control{States: []map[string]any{first, second}})
	requireNativeIdle(t, s, false)
}

func TestOMPIdleRejectsNativeStateRacingAnEvent(t *testing.T) {
	s, control := startIdleOMP(t, false)
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "model_changed", "modelId": "fixture/new"}}})
	requireNativeIdle(t, s, false)
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled()})
	requireNativeIdle(t, s, true)
}

func TestNativeIdleCancellationAndDisconnect(t *testing.T) {
	s, control := startIdleOMP(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, err := s.CanStopRuntime(ctx); ok || err == nil {
		t.Fatalf("canceled probe = %t, %v", ok, err)
	}
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Hang: true})
	ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if ok, err := s.CanStopRuntime(ctx); ok || err == nil {
		t.Fatalf("timed out probe = %t, %v", ok, err)
	}
	disconnected, path := startIdleOMP(t, false)
	idlenative.Write(t, path, idlenative.Control{Disconnect: true})
	if ok, err := disconnected.CanStopRuntime(t.Context()); ok || err == nil {
		t.Fatalf("disconnected probe = %t, %v", ok, err)
	}
	acp, _ := startIdleACP(t, map[string]any{"loadSession": true})
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	if ok, err := acp.CanStopRuntime(ctx); ok || err == nil {
		t.Fatalf("canceled ACP probe = %t, %v", ok, err)
	}
	if err := acp.Close(); err != nil {
		t.Fatal(err)
	}
	requireNativeIdle(t, acp, false)
}

func TestACPIdleRequiresNegotiatedResumption(t *testing.T) {
	for _, capabilities := range []map[string]any{
		{"loadSession": "true"},
		{"sessionCapabilities": map[string]any{"resume": nil}},
		{"sessionCapabilities": map[string]any{"resume": false}},
	} {
		s, _ := startIdleACP(t, capabilities)
		requireNativeIdle(t, s, false)
	}
	s, _ := startIdleACP(t, map[string]any{"sessionCapabilities": map[string]any{"resume": map[string]any{}}})
	requireNativeIdle(t, s, true)
}

func acpIdleUpdate(update map[string]any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "idle-native-session", "update": update}}
}
func acpIdleEvents(t *testing.T, s *ACPSession, control string, events ...map[string]any) {
	t.Helper()
	idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}, Events: events})
	if _, err := s.SetModel(t.Context(), "fixture-acp", "fixture"); err != nil {
		t.Fatal(err)
	}
	idlenative.Write(t, control, idlenative.Control{State: map[string]any{"loadSession": true}})
}

func TestACPIdleRetainsPendingMessagesAndTools(t *testing.T) {
	for _, kind := range []string{"tool_call", "user_message_chunk", "agent_message_chunk", "agent_thought_chunk"} {
		t.Run(kind, func(t *testing.T) {
			s, path := startIdleACP(t, map[string]any{"loadSession": true})
			update := map[string]any{"sessionUpdate": kind, "toolCallId": "tool", "status": "in_progress", "content": map[string]any{"type": "text", "text": "buffered"}}
			acpIdleEvents(t, s, path, acpIdleUpdate(update))
			requireNativeIdle(t, s, false)
			if kind == "tool_call" {
				acpIdleEvents(t, s, path, acpIdleUpdate(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool", "status": "completed"}))
			}
			if err := s.Prompt(t.Context(), "complete", nil); err != nil {
				t.Fatal(err)
			}
			if err := s.WaitForFinish(t.Context()); err != nil {
				t.Fatal(err)
			}
			awaitNativeIdle(t, s)
		})
	}
}

func awaitNativeIdle(t *testing.T, s nativeIdleProber) {
	t.Helper()
	awaitNativeIdleWithin(t, s, 3*time.Second)
}

func awaitNativeIdleWithin(t *testing.T, s nativeIdleProber, limit time.Duration) {
	t.Helper()
	deadline := time.After(limit)
	for {
		ok, err := s.CanStopRuntime(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			return
		}
		select {
		case <-deadline:
			t.Fatal("native runtime did not settle")
		case <-time.After(time.Millisecond):
		}
	}
}

func TestACPIdleFailedTerminalSpawnDoesNotPinRuntime(t *testing.T) {
	s, path := startIdleACP(t, map[string]any{"loadSession": true})
	acpIdleEvents(t, s, path, map[string]any{"jsonrpc": "2.0", "id": 711, "method": "terminal/create", "params": map[string]any{"sessionId": "idle-native-session", "command": filepath.Join(t.TempDir(), "missing-native-executable")}})
	requireNativeIdle(t, s, true)
}

func TestACPIdleRetainsQuietNativeTerminal(t *testing.T) {
	s, path := startIdleACP(t, map[string]any{"loadSession": true})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(t.TempDir(), "exit")
	event := map[string]any{"jsonrpc": "2.0", "id": 712, "method": "terminal/create", "params": map[string]any{
		"sessionId": "idle-native-session", "command": exe, "args": []string{"-test.run=^TestIdleNativePeer$", "--"},
		"env": []map[string]any{{"name": "SystemRoot", "value": os.Getenv("SystemRoot")}, {"name": "BYSPACE_IDLE_NATIVE_FIXTURE", "value": "terminal"}, {"name": "BYSPACE_IDLE_TERMINAL_GATE", "value": gate}},
	}}
	acpIdleEvents(t, s, path, event)
	requireNativeIdle(t, s, false)
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	awaitNativeIdle(t, s)
}

func TestACPIdleRetainsNativeChildrenUntilTheySettle(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("independent"))
	agyWriteSteps(t, dir, "independent", false, agyPlanner(agyCall("read_file", nil)))
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "spawn", "name": "invoke_subagent", "status": "completed", "rawOutput": agyCreated("independent")["content"]})
	child, ok := s.GetSubagent("parent", "independent")
	if !ok || child.Status != "running" {
		t.Fatalf("native child = %#v, found=%t", child, ok)
	}
	requireNativeIdle(t, s, false)
	agyWriteSteps(t, dir, "independent", true, map[string]any{"type": "GENERIC", "status": "DONE", "content": "read"}, agyReply("finished"))
	agyWriteSteps(t, dir, "root", true, agyMessage("system", "2026-12-04T12:00:03Z", "Subagent independent has gone idle."))
	agyPrompt(t, s, dir)
	awaitNativeIdleWithin(t, s, agyInvokeGrace+5*time.Second)
	child, ok = s.GetSubagent("parent", "independent")
	if !ok || child.Status != "completed" {
		t.Fatalf("native child = %#v, found=%t", child, ok)
	}
}

func TestACPIdleRetainsLifecycleDeliveryAndCanceledTurn(t *testing.T) {
	s, path := startIdleACP(t, map[string]any{"loadSession": true})
	started, release := make(chan struct{}), make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()
	stop := s.OnEvent(func(event map[string]any) {
		if event["type"] == "agent_end" {
			close(started)
			<-release
		}
	})
	if err := s.Prompt(t.Context(), "finish", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("native completion not delivered")
	}
	requireNativeIdle(t, s, false)
	releaseOnce()
	stop()
	awaitNativeIdle(t, s)
	idlenative.Write(t, path, idlenative.Control{State: map[string]any{"loadSession": true}, StopReason: "cancelled"})
	if err := s.Prompt(t.Context(), "cancel", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(t.Context()); !errors.Is(err, ErrACPTurnCanceled) {
		t.Fatalf("canceled turn = %v", err)
	}
	requireNativeIdle(t, s, false)
	idlenative.Write(t, path, idlenative.Control{State: map[string]any{"loadSession": true}})
	if err := s.Prompt(t.Context(), "finish cleanly", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitNativeIdle(t, s)
}

func TestOMPIdleRetainsDeferredEventDelivery(t *testing.T) {
	s, path := startIdleOMP(t, false)
	started, release := make(chan struct{}), make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer releaseOnce()
	stop := s.OnEvent(func(event map[string]any) {
		if event["type"] == "model_changed" {
			close(started)
			<-release
		}
	})
	defer stop()
	idlenative.Write(t, path, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "model_changed", "modelId": "fixture/new"}}})
	completed := make(chan error, 1)
	go func() { _, err := s.GetState(t.Context()); completed <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("native event not delivered")
	}
	requireNativeIdle(t, s, false)
	releaseOnce()
	if err := <-completed; err != nil {
		t.Fatal(err)
	}
	idlenative.Write(t, path, idlenative.Control{State: idlenative.Settled()})
	awaitNativeIdle(t, s)
}

func TestOMPBackgroundSnapshotPreservesUnknownJobsAndMalformedState(t *testing.T) {
	s, path := startIdleOMP(t, false)
	jobs, observed, valid := s.OMPBackgroundWorkSnapshot()
	if len(jobs) != 0 || observed || valid {
		t.Fatalf("initial snapshot = %v %t %t", jobs, observed, valid)
	}
	event := map[string]any{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": `{"v":1,"jobs":[{"id":"job","type":"unknown","label":"Work","command":"fixture"}]}`}
	ompIdleEvents(t, s, path, event)
	jobs, observed, valid = s.OMPBackgroundWorkSnapshot()
	if !observed || !valid || len(jobs) != 1 || jobs[0].Type != "unknown" {
		t.Fatalf("native snapshot = %v %t %t", jobs, observed, valid)
	}
	jobs[0].ID = "mutated"
	again, _, _ := s.OMPBackgroundWorkSnapshot()
	if again[0].ID != "job" {
		t.Fatal("caller changed the owned roster")
	}
	event["statusText"] = `{"v":1,"jobs":"unknown"}`
	ompIdleEvents(t, s, path, event)
	jobs, observed, valid = s.OMPBackgroundWorkSnapshot()
	if !observed || valid || len(jobs) != 0 {
		t.Fatalf("malformed snapshot = %v %t %t", jobs, observed, valid)
	}
	requireNativeIdle(t, s, false)
}
