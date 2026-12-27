package server

import (
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type terminalEventSession struct {
	*switchEventSession
	readSequence func()
	token        string
}

func (s *terminalEventSession) TurnToken() string { return s.token }
func (s *terminalEventSession) StreamSeq() int {
	if s.readSequence != nil {
		s.readSequence()
	}
	return s.ManagedSession.StreamSeq()
}

func newTerminalEventSession(t *testing.T, readSequence func()) (*Server, *terminalEventSession, store.AgentRecord) {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := store.AgentRecord{
		ID: "terminal-owner", Provider: "mock", Cwd: t.TempDir(), LastStatus: "running",
		Persistence: &store.AgentPersistenceHandle{Provider: "mock", SessionID: "current-session", NativeHandle: "current-session"},
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	wire := &terminalEventSession{
		switchEventSession: &switchEventSession{ManagedSession: &syncStateSession{
			ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		}},
		readSequence: readSequence,
		token:        "current-token",
	}
	if _, err := srv.registerAgentSession(rec, wire); err != nil {
		t.Fatal(err)
	}
	wire.deliver(map[string]any{"type": "byspace_turn_started", "turnId": "current"})
	return srv, wire, rec
}

func TestTurnStartOrdersDurableStatusAfterOverlappingCompletion(t *testing.T) {
	for _, start := range []string{"byspace_turn_started", "turn_start"} {
		t.Run(start, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			rec := store.AgentRecord{ID: "turn-order", Cwd: t.TempDir(), Provider: "mock", LastStatus: "idle",
				Persistence:     &store.AgentPersistenceHandle{Provider: "mock", SessionID: "native", NativeHandle: "native"},
				ProviderHistory: &store.ProviderHistory{},
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			peer := &idleStubSession{}
			if _, err := srv.registerAgentSession(rec, peer); err != nil {
				t.Fatal(err)
			}
			peer.emit(map[string]any{"type": start, "turnId": "first"})
			gate := &turnCompletedRecordGate{entered: make(chan struct{}), release: make(chan struct{})}
			unblock := sync.OnceFunc(func() { close(gate.release) })
			defer unblock()
			peer.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "custom_message", CustomType: "gate", Content: "first", Display: true, Details: gate}}})
			var events sync.WaitGroup
			events.Go(func() { peer.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "first"}) })
			awaitShutdownSignal(t, gate.entered, "first outcome write")
			events.Go(func() { peer.emit(map[string]any{"type": start, "turnId": "second"}) })
			unblock()
			events.Wait()
			saved, err := srv.store.GetAgent(rec.ID)
			if err != nil || saved == nil || saved.LastStatus != "running" || saved.LastActivityAt == "" {
				t.Fatalf("second turn inherited stale status: %+v err=%v", saved, err)
			}
			if got := srv.currentTurn(rec.ID); got.state != turnRunning || !strings.HasSuffix(got.id, ":second") {
				t.Fatalf("second turn did not own the runtime: %+v", got)
			}
		})
	}
}

func TestStaleTerminalEventDoesNotSettleNewTurn(t *testing.T) {
	for _, kind := range []string{"byspace_turn_completed", "byspace_turn_canceled", "byspace_turn_failed"} {
		for _, stale := range []struct{ name, id, token string }{
			{"old token", "current", "old-token"},
			{"old turn without token", "previous", ""},
		} {
			t.Run(kind+"/"+stale.name, func(t *testing.T) {
				srv, wire, rec := newTerminalEventSession(t, nil)
				sink := attachRecordingSink(srv)
				wire.deliver(map[string]any{"type": kind, "turnId": stale.id, "turnToken": stale.token, "error": "old failure"})
				if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.LastStatus != "running" || saved.RequiresAttention {
					t.Fatalf("stale event changed current durable turn: %+v err=%v", saved, err)
				}
				if got := srv.currentTurn(rec.ID); got.state != turnRunning {
					t.Fatalf("current turn = %+v, want running", got)
				}
				if frames := decodeRecordedMessages(t, sink); len(frames) != 0 {
					t.Fatalf("stale event published %d frames: %+v", len(frames), frames)
				}
			})
		}
	}
}

func TestStaleFailureCannotOverwriteAlreadyCompletedTurn(t *testing.T) {
	srv, wire, rec := newTerminalEventSession(t, nil)
	wire.deliver(map[string]any{"type": "byspace_turn_completed", "turnId": "current"})
	wire.deliver(map[string]any{"type": "byspace_turn_started", "turnId": "next"})
	wire.deliver(map[string]any{"type": "byspace_turn_completed", "turnId": "next"})
	wire.deliver(map[string]any{"type": "byspace_turn_failed", "turnId": "current", "error": "late failure"})
	if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.LastStatus != "idle" || saved.LastError != nil {
		t.Fatalf("late failure overwrote success: %+v err=%v", saved, err)
	}
	if got := srv.currentTurn(rec.ID); got.state != turnCompleted {
		t.Fatalf("current turn = %+v, want completed", got)
	}
}

func TestUnannouncedFailureCannotReplaceSettledTurn(t *testing.T) {
	srv, wire, rec := newTerminalEventSession(t, nil)
	wire.deliver(map[string]any{"type": "byspace_turn_completed", "turnId": "current"})
	// Let the completed turn's legitimate final usage update reach the wire
	// before observing the delayed event.
	if err := srv.runtimeForRead(rec.ID).waitForUsage(t.Context()); err != nil {
		t.Fatal(err)
	}
	observer := attachRecordingSink(srv)
	wire.deliver(map[string]any{"type": "byspace_turn_failed", "turnId": "not-an-admitted-turn", "error": "out of order"})
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.LastStatus != "idle" || saved.LastError != nil {
		t.Fatalf("unannounced failure replaced completed turn: %+v err=%v", saved, err)
	}
	if frames := decodeRecordedMessages(t, observer); len(frames) != 0 {
		t.Fatalf("unannounced failure published %d frames: %+v", len(frames), frames)
	}
}

func TestTurnCannotClaimAnotherSessionsFirstPersistenceHandle(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	rec := store.AgentRecord{ID: "first-handle", Cwd: t.TempDir(), Provider: "mock", LastStatus: "idle"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	peer := &idleStubSession{}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	// The registered peer has no handle to report. A persisted native handle
	// is not evidence of ownership merely because the provider is the same.
	rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "replacement", NativeHandle: "replacement"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	observer := attachRecordingSink(srv)
	inbound := srv.openInboundSession(t.Context(), observer)
	defer inbound.cancelSession()
	inbound.handleTextFrame(subscribeFrame(t, "watch", []string{rec.ID}))
	observer.reset()
	peer.emit(map[string]any{"type": "byspace_turn_started", "turnId": "stale"})
	peer.emit(map[string]any{"type": "byspace_turn_failed", "turnId": "stale", "error": "prior runtime"})
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.LastStatus != "idle" || saved.LastError != nil || saved.RequiresAttention {
		t.Errorf("stale turn changed replacement: %+v %v", saved, err)
	}
	if got := observer.count(); got != 0 {
		t.Fatalf("stale turn published %d frames: %v", got, sessionTypes(observer))
	}
}

func TestTerminalEventCannotSettleReplacement(t *testing.T) {
	for _, kind := range []string{"byspace_turn_completed", "byspace_turn_canceled", "byspace_turn_failed"} {
		for _, replacement := range []string{"session", "turn", "token"} {
			t.Run(kind+"/"+replacement, func(t *testing.T) {
				var replace func()
				srv, wire, rec := newTerminalEventSession(t, sync.OnceFunc(func() { replace() }))
				var observer *recordingSink
				replace = func() {
					switch replacement {
					case "session":
						rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "new", NativeHandle: "new"}
						if err := srv.store.UpsertAgent(rec); err != nil {
							t.Fatal(err)
						}
					case "token":
						// A new prompt has been admitted, but turn_started is still in flight.
						wire.token = "next-token"
					case "turn":
						wire.deliver(map[string]any{"type": "byspace_turn_started", "turnId": "new"})
					}
					observer = attachRecordingSink(srv)
				}
				wire.deliver(map[string]any{"type": kind, "turnId": "current", "turnToken": "current-token", "error": "old failure"})
				if observer == nil {
					t.Fatal("provider sequence not read")
				}
				if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.LastStatus != "running" || saved.RequiresAttention || saved.LastError != nil || saved.Persistence == nil || saved.Persistence.SessionID != rec.Persistence.SessionID {
					t.Fatalf("stale callback changed replacement: %+v err=%v", saved, err)
				}
				if frames := decodeRecordedMessages(t, observer); len(frames) != 0 {
					t.Fatalf("stale event published %d frames: %+v", len(frames), frames)
				}
			})
		}
	}
}

// The attention frame follows the durable commit, but socket delivery can
// yield to removal before the same callback sends its timeline frame.
func TestDeletedAgentDoesNotPublishAfterTerminalAttention(t *testing.T) {
	for _, kind := range []string{"byspace_turn_completed", "byspace_turn_failed"} {
		t.Run(kind, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			rec := storedAgent(t, srv, "remove-after-commit", "mock", "owned-session")
			peer := &idleStubSession{}
			if _, err := srv.registerAgentSession(rec, peer); err != nil {
				t.Fatal(err)
			}
			peer.emit(map[string]any{"type": "byspace_turn_started", "turnId": "current"})
			sink := &recordingSink{}
			inbound := srv.openInboundSession(t.Context(), sink)
			defer inbound.cancelSession()
			inbound.handleTextFrame(helloFrame(t))
			inbound.handleTextFrame(subscribeFrame(t, "view", []string{rec.ID}))
			sink.reset()
			sink.mu.Lock()
			sink.onText = func(text string) {
				if strings.Contains(text, `"agent_attention_required"`) {
					srv.handleDeleteAgent(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "requestId": "delete"}))
				}
			}
			sink.mu.Unlock()
			peer.emit(map[string]any{"type": kind, "turnId": "current", "error": "failed"})
			frames := sessionTypes(sink)
			if len(frames) != 3 || frames[0] != "agent_attention_required" || frames[1] != "agent_deleted" || frames[2] != "agent.delete.response" {
				t.Fatalf("expected attention then deletion and its paired response, got %v", frames)
			}
			if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved != nil {
				t.Fatalf("deleted record reappeared: %+v err=%v", saved, err)
			}
		})
	}
}

func TestTerminalEventCannotPublishAfterDelete(t *testing.T) {
	for _, kind := range []string{"byspace_turn_completed", "byspace_turn_canceled", "byspace_turn_failed"} {
		t.Run(kind, func(t *testing.T) {
			entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			srv, wire, rec := newTerminalEventSession(t, sync.OnceFunc(func() {
				close(entered)
				<-release
			}))
			defer func() { resume(); <-done }()
			go func() {
				defer close(done)
				wire.deliver(map[string]any{"type": kind, "turnId": "current", "turnToken": "current-token"})
			}()
			awaitShutdownSignal(t, entered, "terminal timeline sequence read")
			caller := &recordingSink{}
			srv.handleDeleteAgent(t.Context(), caller, request(t, map[string]any{"agentId": rec.ID, "requestId": "remove"}))
			if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved != nil {
				t.Fatalf("delete failed while reading the sequence: %+v err=%v", saved, err)
			}
			observer := attachRecordingSink(srv)
			srv.mu.Lock()
			srv.timelineViews[observer] = map[string]bool{rec.ID: true}
			srv.mu.Unlock()
			resume()
			awaitShutdownSignal(t, done, "retired terminal callback")
			if frames := decodeRecordedMessages(t, observer); len(frames) != 0 {
				t.Fatalf("deleted agent reappeared in %d frames: %+v", len(frames), frames)
			}
		})
	}
}
