package server

import (
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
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
