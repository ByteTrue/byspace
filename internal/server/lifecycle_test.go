package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/naming"
	"github.com/ByteTrue/byspace/internal/store"
)

type lifecycleBlockingSession struct {
	providers.ManagedSession
	started   chan struct{}
	release   chan struct{}
	startOnce sync.Once
	calls     atomic.Int32
	err       error
}

func newLifecycleBlockingSession(err error) *lifecycleBlockingSession {
	return &lifecycleBlockingSession{
		ManagedSession: newRecordingNativeSession(),
		started:        make(chan struct{}),
		release:        make(chan struct{}),
		err:            err,
	}
}

func (s *lifecycleBlockingSession) CloseAndWait() error {
	s.calls.Add(1)
	s.startOnce.Do(func() { close(s.started) })
	<-s.release
	return s.err
}

// Close owns one shutdown. A second caller joins the first instead of running every shutdown
// step (including provider closes) a second time, and repeats the same outcome.
func TestServerCloseIsIdempotentAndJoinsConcurrentCallers(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	sessionErr := errors.New("controlled close failure")
	session := newLifecycleBlockingSession(sessionErr)
	release := sync.OnceFunc(func() { close(session.release) })
	t.Cleanup(func() {
		release()
		_ = srv.Close()
	})

	rec := store.AgentRecord{ID: "agt_close_once", Provider: "mock", Cwd: t.TempDir()}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	srv.agents[rec.ID] = &managedAgent{record: rec, session: session}
	srv.mu.Unlock()

	firstDone := make(chan error, 1)
	go func() { firstDone <- srv.Close() }()
	select {
	case <-session.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first Close did not reach the provider close")
	}

	secondDone := make(chan error, 1)
	go func() { secondDone <- srv.Close() }()

	release()
	firstErr := <-firstDone
	secondErr := <-secondDone
	if session.calls.Load() != 1 {
		t.Fatalf("provider close ran %d times, want 1", session.calls.Load())
	}
	if !errors.Is(firstErr, sessionErr) || !errors.Is(secondErr, sessionErr) {
		t.Fatalf("concurrent Close results = (%v, %v), want both %v", firstErr, secondErr, sessionErr)
	}
	if err := srv.Close(); !errors.Is(err, sessionErr) {
		t.Fatalf("repeated Close = %v, want %v", err, sessionErr)
	}
	if session.calls.Load() != 1 {
		t.Fatalf("repeated Close reran provider close: %d calls", session.calls.Load())
	}
}

// A periodic task is owned by the Server's shutdown barrier: stopping the poller cancels it, and
// the wait joins a tick already in progress before returning.
func TestBackgroundLoopStopCancelsAndWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &Server{pollStop: make(chan struct{}), bgCtx: context.Background()}
		started := make(chan struct{})
		release := make(chan struct{})
		if !srv.startBackgroundLoop(10*time.Second, func(time.Time) {
			close(started)
			<-release
		}) {
			t.Fatal("background loop did not start")
		}
		time.Sleep(10 * time.Second)
		<-started

		stopped := make(chan struct{})
		go func() {
			close(srv.pollStop)
			srv.bgWg.Wait()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-stopped:
			t.Fatal("shutdown returned while a canceled loop tick was still running")
		default:
		}
		close(release)
		<-stopped
	})
}

// A delayed task waits on the Server's background context; Close cancels that wait and joins the
// caller instead of leaving a timer to mutate server state afterwards.
func TestServerCloseCancelsPendingDelayedTask(t *testing.T) {
	srv, closeServer := newShutdownTestServer(t)
	ran := make(chan struct{})
	if !srv.afterBackground(time.Hour, func() { close(ran) }) {
		t.Fatal("delayed task was refused before Close")
	}
	if err := closeServer(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ran:
		t.Fatal("delayed task ran after Close")
	default:
	}
}

// A delayed task that already started is waited on like any other background task.
func TestServerCloseWaitsForRunningDelayedTask(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_DISABLE_FILE_OBSERVATION", "1")
	synctest.Test(t, func(t *testing.T) {
		srv, err := New(isolatedServerOptions(t, Options{
			HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true,
		}))
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan struct{})
		release := make(chan struct{})
		if !srv.afterBackground(0, func() {
			close(started)
			<-release
		}) {
			t.Fatal("delayed task was refused before Close")
		}
		<-started
		closeDone := make(chan error, 1)
		go func() { closeDone <- srv.Close() }()
		synctest.Wait()
		select {
		case err := <-closeDone:
			t.Fatalf("Close returned while a delayed task was still running: %v", err)
		default:
		}
		close(release)
		if err := <-closeDone; err != nil {
			t.Fatal(err)
		}
	})
}

// The auto-name flight retention timer is a delayed task too; Close cancels it instead of letting
// it fire into the server's maps after shutdown.
func TestServerCloseCancelsAutoNameFlightCleanup(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_DISABLE_FILE_OBSERVATION", "1")
	synctest.Test(t, func(t *testing.T) {
		srv, err := New(isolatedServerOptions(t, Options{
			HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true,
		}))
		if err != nil {
			t.Fatal(err)
		}
		srv.namingGenerator = &fakeNamingGenerator{
			fn: func(context.Context, string) (naming.Result, error) {
				return naming.Result{Title: "Canceled cleanup"}, nil
			},
		}
		flight, _ := srv.getOrStartWorkspaceNamingFlight(
			"ws_close_cleanup", t.TempDir(), workspaceFirstAgent{Prompt: "Fix the cleanup timer"}, false,
		)
		if flight == nil {
			t.Fatal("naming flight did not start")
		}
		<-flight.done
		if flight.err != nil {
			t.Fatalf("naming flight error: %v", flight.err)
		}
		if err := srv.Close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(autoNameFlightRetention + time.Second)
		srv.autoNameMu.Lock()
		_, kept := srv.autoNameFlights["ws_close_cleanup"]
		srv.autoNameMu.Unlock()
		if !kept {
			t.Fatal("auto-name cleanup timer fired after Close")
		}
	})
}

// The warmup option is startup configuration, not a Server field read after construction. Keep
// the duplicate field retired.
func TestServerHasNoStoredWarmupField(t *testing.T) {
	source := readSourceForTest(t, "server.go")
	if strings.Contains(source, "skipProviderCatalogWarmup") {
		t.Fatal("Server stores a duplicate provider catalog warmup field")
	}
	if !strings.Contains(source, "SkipProviderCatalogWarmup bool") {
		t.Fatal("Options.SkipProviderCatalogWarmup disappeared when the stored field was removed")
	}
}

// Steady-state pollers, delayed cleanup and catalog refresh all run through the owned lifecycle
// helpers rather than each file keeping its own start/stop loop.
func TestRuntimeWorkUsesOwnedLifecycleHelpers(t *testing.T) {
	for _, name := range []string{
		"background_fetch.go", "runtime_metrics.go", "idle_runtime_cleanup.go",
		"chief_server.go", "runtime_services.go", "update_watcher.go",
	} {
		if strings.Contains(readSourceForTest(t, name), "time.NewTicker") {
			t.Fatalf("%s owns a raw ticker instead of using startBackgroundLoop", name)
		}
	}
	if strings.Contains(readSourceForTest(t, "workspace_auto_name.go"), "time.AfterFunc") {
		t.Fatal("workspace_auto_name.go owns a raw delayed timer instead of using afterBackground")
	}
	if strings.Contains(readSourceForTest(t, "provider_catalog.go"), "context.AfterFunc(ctx, s.providerCatalogSchedule.stop)") {
		t.Fatal("provider catalog schedule has a second context-driven stop path")
	}
}

// The docs cite live symbols without pinning unstable Go line numbers.
func TestTimelineSyncDocReferencesCurrentLiveStreamOwner(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "timeline-sync.md"))
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`server\.go:\d+`).Match(raw) {
		t.Fatal("docs/timeline-sync.md pins a server.go line number that moves with refactors")
	}
	if !bytes.Contains(raw, []byte("broadcastSessionMsg")) || !bytes.Contains(raw, []byte("internal/server/server.go")) {
		t.Fatal("docs/timeline-sync.md no longer names the server live stream forwarding owner")
	}
}
