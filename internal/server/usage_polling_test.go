package server

import (
	"context"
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

type archiveUsageSession struct{ *gatedUsageSession }

func (p *archiveUsageSession) CloseAndWait() error { return p.Close() }

func TestRuntimeCloseDrainsUsageBeforeClosingProvider(t *testing.T) {
	for _, tc := range []struct {
		name         string
		closeRuntime func(*managedPi) error
	}{
		{"replacement", (*managedPi).closeSession},
		{"workspace archive", (*managedPi).closeForWorkspaceArchive},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := &archiveUsageSession{&gatedUsageSession{
					entered: make(chan context.Context, 1), release: make(chan struct{}),
					exited: make(chan struct{}), closed: make(chan struct{}),
				}}
				mp := &managedPi{session: peer}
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

func TestRuntimeCloseWaitsForSupersededFinalUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &gatedUsageSession{
			entered: make(chan context.Context, 1), release: make(chan struct{}),
			exited: make(chan struct{}), closed: make(chan struct{}),
		}
		srv := &Server{}
		mp := &managedPi{session: peer}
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
		mp := &managedPi{session: peer}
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
