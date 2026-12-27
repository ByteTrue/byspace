package server

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type gatedUsageSession struct {
	idleStubSession
	entered chan context.Context
	release chan struct{}
	exited  chan struct{}
	closed  chan struct{}
}

func (p *gatedUsageSession) Usage(ctx context.Context) *sdk.AgentUsage {
	defer close(p.exited)
	p.entered <- ctx
	<-p.release
	// Even providers that deliver a result while unwinding must not publish it.
	return &sdk.AgentUsage{}
}

func (p *gatedUsageSession) Close() error {
	close(p.closed)
	return p.idleStubSession.Close()
}

// A sampler can still be in the provider when shutdown starts. Its cancellation
// must reach that call, and the provider must not be closed underneath it.
func TestServerCloseDrainsAgentUsageBeforeClosingProvider(t *testing.T) {
	for _, phase := range []string{"periodic", "final"} {
		t.Run(phase, func(t *testing.T) {
			srv, closeServer := newShutdownTestServer(t)
			peer := &gatedUsageSession{
				entered: make(chan context.Context, 1), release: make(chan struct{}),
				exited: make(chan struct{}), closed: make(chan struct{}),
			}
			unblock := sync.OnceFunc(func() { close(peer.release) })
			defer unblock()
			rec := store.AgentRecord{ID: "metered", Cwd: t.TempDir(), Provider: "mock", LastStatus: "idle",
				Persistence: &store.AgentPersistenceHandle{Provider: "mock", SessionID: "metered", NativeHandle: "metered"},
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.registerAgentSession(rec, peer); err != nil {
				t.Fatal(err)
			}
			peer.emit(map[string]any{"type": "byspace_turn_started", "turnId": "turn"})
			if phase == "final" {
				peer.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "turn"})
			}
			var request context.Context
			select {
			case request = <-peer.entered:
			case <-time.After(10 * time.Second):
				t.Fatal("usage request never reached provider")
			}
			sink := addTestClient(srv)
			done := make(chan error, 1)
			go func() { done <- closeServer() }()
			defer func() {
				unblock()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(10 * time.Second):
					t.Error("server did not drain usage after release")
				}
			}()
			select {
			case <-request.Done():
				if request.Err() != context.Canceled {
					t.Fatalf("usage request timed out instead of being canceled: %v", request.Err())
				}
			case <-peer.closed:
				t.Fatal("closed provider with a usage call still in flight")
			case <-time.After(12 * time.Second):
				t.Fatal("shutdown did not cancel usage")
			}
			unblock()
			awaitShutdownSignal(t, peer.closed, "provider closed after usage drained")
			select {
			case <-peer.exited:
			default:
				t.Fatal("provider closed before its last usage call exited")
			}
			if got := sessionTypes(sink); len(got) != 0 {
				t.Fatalf("published canceled usage during shutdown: %v", got)
			}
		})
	}
}

// A provider can return from WaitForFinish while its final usage projection
// is still writing to the last client. That is not a competing prompt.
func TestProviderSwitchJoinsFinalUsageDelivery(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	cfg := srv.store.LoadDaemonConfig()
	cfg["providers"] = map[string]any{"other": map[string]any{"extends": "mock", "enabled": true}}
	if _, err := srv.store.SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	rec := storedAgent(t, srv, "switch-final-usage", "mock", "source-session")
	peer := &gatedUsageSession{
		entered: make(chan context.Context, 1), release: make(chan struct{}),
		exited: make(chan struct{}), closed: make(chan struct{}),
	}
	unblock := sync.OnceFunc(func() { close(peer.release) })
	defer unblock()
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	peer.emit(map[string]any{"type": "byspace_turn_started", "turnId": "first"})
	peer.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "first"})
	var usage context.Context
	select {
	case usage = <-peer.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("final usage did not reach provider")
	}
	sending, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	observer := addTestClient(srv)
	hold := sync.OnceFunc(func() { close(sending); <-resume })
	observer.mu.Lock()
	observer.onText = func(text string) {
		if strings.Contains(text, `"lastUsage"`) {
			hold()
		}
	}
	observer.mu.Unlock()
	unblock()
	awaitShutdownSignal(t, sending, "final usage delivery")
	caller := &recordingSink{}
	raw := request(t, map[string]any{"agentId": rec.ID, "text": "second", "messageId": "message-2", "providerSwitch": map[string]any{"provider": "other"}})
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleSendAgentMessage(t.Context(), caller, raw)
	}()
	defer func() { release(); awaitShutdownSignal(t, done, "switch after delivery") }()
	select {
	case <-done:
		t.Fatalf("switch returned before final usage settled: %v", responsePayload(t, caller))
	case <-usage.Done():
		if usage.Err() != context.Canceled {
			t.Fatalf("final usage expired instead of being canceled: %v", usage.Err())
		}
	}
	release()
	awaitShutdownSignal(t, done, "switch after delivery")
	if p := responsePayload(t, caller); p["accepted"] != true {
		t.Fatalf("provider switch refused after delivery: %v", p)
	}
	if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.Provider != "other" {
		t.Fatalf("replacement not persisted: %+v err=%v", saved, err)
	}
}

// A failed status write leaves the outcome pending, not the provider running.
// Observe the in-flight request itself: no later turn or shutdown should have
// to cancel it, and the eventual answer must not publish usage.
func TestTerminalWriteFailureCancelsProviderUsage(t *testing.T) {
	for _, kind := range []string{"byspace_turn_completed", "byspace_turn_canceled", "byspace_turn_failed"} {
		t.Run(kind, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			peer := &gatedUsageSession{
				entered: make(chan context.Context, 1), release: make(chan struct{}),
				exited: make(chan struct{}), closed: make(chan struct{}),
			}
			release := sync.OnceFunc(func() { close(peer.release) })
			defer release()
			rec := store.AgentRecord{ID: "failed-settlement", Cwd: t.TempDir(), Provider: "mock", LastStatus: "running",
				Persistence: &store.AgentPersistenceHandle{Provider: "mock", SessionID: "metered", NativeHandle: "metered"},
			}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			if _, err := srv.registerAgentSession(rec, peer); err != nil {
				t.Fatal(err)
			}
			peer.emit(map[string]any{"type": "byspace_turn_started", "turnId": "turn"})
			var request context.Context
			select {
			case request = <-peer.entered:
			case <-time.After(10 * time.Second):
				t.Fatal("provider did not receive a usage request")
			}
			restore := relocateAgentRecordForFailedWrite(t, srv.homeDir, rec.ID, rec.Cwd)
			sink := addTestClient(srv)
			peer.emit(map[string]any{"type": kind, "turnId": "turn", "error": "provider failed"})
			if request.Err() != context.Canceled {
				t.Fatalf("terminal write failure left the usage request running: %v", request.Err())
			}
			release()
			awaitShutdownSignal(t, peer.exited, "canceled provider usage")
			restore()
			saved, err := srv.store.GetAgent(rec.ID)
			if err != nil || saved == nil || saved.LastStatus != "running" || saved.RequiresAttention || saved.Usage != nil {
				t.Fatalf("failed terminal write changed the record: %+v err=%v", saved, err)
			}
			if got := sessionTypes(sink); len(got) != 0 {
				t.Fatalf("published an uncommitted outcome: %v", got)
			}
		})
	}
}

type archiveUsageSession struct{ *gatedUsageSession }

func (p *archiveUsageSession) CloseAndWait() error { return p.Close() }

func TestRuntimeCloseDrainsUsageBeforeClosingProvider(t *testing.T) {
	for _, tc := range []struct {
		name         string
		closeRuntime func(*managedAgent) error
	}{
		{"replacement", (*managedAgent).closeSession},
		{"workspace archive", (*managedAgent).closeForArchive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := &archiveUsageSession{&gatedUsageSession{
					entered: make(chan context.Context, 1), release: make(chan struct{}),
					exited: make(chan struct{}), closed: make(chan struct{}),
				}}
				mp := &managedAgent{session: peer}
				mp.startUsageSample(&Server{}, peer, true)
				request := <-peer.entered
				result := make(chan error, 1)
				go func() { result <- tc.closeRuntime(mp) }()
				synctest.Wait()
				if request.Err() != context.Canceled {
					t.Errorf("provider usage was not canceled: %v", request.Err())
				}
				select {
				case <-peer.closed:
					t.Error("provider closed while final usage was in flight")
				default:
				}
				close(peer.release)
				if err := <-result; err != nil {
					t.Fatal(err)
				}
				<-peer.closed
				<-peer.exited
			})
		})
	}
}

func TestSwitchWaitsForOnlyTheCapturedFinalLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &gatedUsageSession{
			entered: make(chan context.Context, 1), release: make(chan struct{}), exited: make(chan struct{}),
		}
		srv := &Server{}
		mp := &managedAgent{session: peer}
		mp.startUsageSample(srv, peer, true)
		request := <-peer.entered
		result := make(chan error, 1)
		go func() { result <- mp.drainFinalUsage(t.Context()) }()
		<-request.Done()
		if request.Err() != context.Canceled {
			t.Fatalf("switch did not cancel the provider lookup: %v", request.Err())
		}
		// A new provider turn can arrive before the canceled request unwinds.
		// Its periodic sampler must not extend the switch's wait indefinitely.
		mp.startUsagePolling(srv, peer)
		defer mp.stopAndDrainUsage()
		close(peer.release)
		synctest.Wait()
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("switch joined the next turn's periodic sampler")
		}
	})
}

func TestRuntimeCloseWaitsForSupersededFinalUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &gatedUsageSession{
			entered: make(chan context.Context, 1), release: make(chan struct{}),
			exited: make(chan struct{}), closed: make(chan struct{}),
		}
		srv := &Server{}
		mp := &managedAgent{session: peer}
		mp.startUsageSample(srv, peer, true)
		request := <-peer.entered
		mp.startUsagePolling(srv, peer)
		if request.Err() != context.Canceled {
			t.Error("new turn did not cancel the previous final sample")
		}
		result := make(chan error, 1)
		go func() { result <- mp.closeSession() }()
		synctest.Wait()
		select {
		case <-peer.closed:
			t.Error("provider closed before the superseded worker exited")
		default:
		}
		close(peer.release)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		<-peer.closed
		<-peer.exited
	})
}

// Several terminal callbacks can stop the same sampler. The provider call
// must observe cancellation even if none of its own deadline has elapsed.
func TestStopUsagePollingStopsTheSamplerOnceAcrossConcurrentTurnEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &Server{}
		peer := &gatedUsageSession{entered: make(chan context.Context, 1), release: make(chan struct{}), exited: make(chan struct{})}
		mp := &managedAgent{session: peer}
		mp.startUsagePolling(srv, peer)
		mp.startUsagePolling(srv, peer)
		var request context.Context
		select {
		case request = <-peer.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("provider did not receive a usage request")
		}
		release := make(chan struct{})
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				<-release
				mp.stopUsagePolling()
			})
		}
		close(release)
		wg.Wait()
		close(peer.release)
		if request.Err() != context.Canceled {
			t.Fatalf("provider usage was not canceled by turn end: %v", request.Err())
		}
		<-peer.exited
	})
}
