package server

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/ByteTrue/byspace/internal/gitdiff"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// newTrackerServer builds an isolated server and returns an idempotent Close wrapper so a test can
// assert on the Close barrier and still let cleanup run safely.
func newTrackerServer(t *testing.T) (*Server, func() error) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: filepath.Join(t.TempDir(), "home"),
		Version: "test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	var closeErr error
	closeFn := func() error {
		once.Do(func() { closeErr = srv.Close() })
		return closeErr
	}
	t.Cleanup(func() { _ = closeFn() })
	return srv, closeFn
}

func addConnectedSink(srv *Server, sink frameSink) {
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
}

// A registration replays the current diff before returning. Its sender belongs
// to the tracker, so waiting for the RPC before canceling the sender deadlocks.
type blockedReplaySink struct {
	recordingSink
	started chan struct{}
	unblock chan struct{}
}

func (s *blockedReplaySink) SendBinary(ctx context.Context, _ []byte) error {
	close(s.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.unblock:
		return context.Canceled
	}
}

func TestCloseCancelsDiffReplayBeforeWaitingForRegistration(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "a.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "a.txt", "two\n")
	srv, closeServer := newTrackerServer(t)
	first := addTestClient(srv)
	srv.RegisterDiffSubscription("first", first, repo, map[string]any{"mode": "uncommitted"})
	waitForDiffUpdate(t, first, func(map[string]any) bool { return true })

	sink := &blockedReplaySink{started: make(chan struct{}), unblock: make(chan struct{})}
	defer close(sink.unblock)
	frame := request(t, map[string]any{"type": "session", "message": map[string]any{
		"type": "subscribe_checkout_diff_request", "requestId": "replay",
		"subscriptionId": "second", "cwd": repo, "compare": map[string]any{"mode": "uncommitted"},
	}})
	// Keep the peer connected until Close completes. Returning EOF immediately
	// would now cancel the async registration before it reached replay.
	peerGone := make(chan struct{})
	disconnect := sync.OnceFunc(func() { close(peerGone) })
	defer disconnect()
	served := make(chan struct{})
	go func() {
		defer close(served)
		srv.serveSessionOnSinkGreeted(t.Context(), sink, func(context.Context) (e2ee.Frame, error) {
			if frame == nil {
				<-peerGone
				return e2ee.Frame{}, context.Canceled
			}
			next := frame
			frame = nil
			return e2ee.Frame{Data: next}, nil
		}, true)
	}()
	awaitTransportSignal(t, sink.started, 1, "replayed diff reaches the second client")
	done := make(chan error, 1)
	go func() { done <- closeServer() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for diff registration before canceling the blocked replay")
	}
	disconnect()
	awaitTransportSignal(t, served, 1, "second client finishes disconnecting")
	waitForSinkReleased(t, srv, sink)
}

// A real send or lookup can still be unwinding after its context is canceled.
// Observe completion at the return from Close, not after a scheduling delay.
type checkoutShutdownProbe struct {
	entered chan context.Context
	release chan struct{}
	exited  chan struct{}
	once    sync.Once
}

func newCheckoutShutdownProbe(t *testing.T) *checkoutShutdownProbe {
	t.Helper()
	p := &checkoutShutdownProbe{entered: make(chan context.Context, 1), release: make(chan struct{}), exited: make(chan struct{})}
	t.Cleanup(p.unblock)
	return p
}

func (p *checkoutShutdownProbe) unblock() { p.once.Do(func() { close(p.release) }) }

func (p *checkoutShutdownProbe) block(ctx context.Context) {
	p.entered <- ctx
	defer close(p.exited)
	<-p.release
}

func (p *checkoutShutdownProbe) checkClose(t *testing.T, closeServer func() error) {
	t.Helper()
	var ctx context.Context
	select {
	case ctx = <-p.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("checkout operation did not start")
	}
	if ctx.Done() == nil {
		t.Fatal("checkout operation received a non-cancelable context")
	}
	done := make(chan error, 1)
	go func() {
		err := closeServer()
		select {
		case <-p.exited:
		default:
			t.Error("Close returned before the checkout operation exited")
		}
		done <- err
	}()
	awaitTransportSignal(t, ctx.Done(), 1, "checkout operation canceled by Close")
	p.unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the checkout operation exited")
	}
}

type checkoutShutdownSink struct {
	recordingSink
	probe   *checkoutShutdownProbe
	message string
	first   sync.Once
}

func (s *checkoutShutdownSink) SendBinary(ctx context.Context, data []byte) error {
	if s.message == "" && len(data) > 0 && data[0] == gitdiff.OpcodeBegin {
		s.first.Do(func() { s.probe.block(ctx) })
	}
	return s.recordingSink.SendBinary(ctx, data)
}

func (s *checkoutShutdownSink) SendText(ctx context.Context, text string) error {
	if s.message != "" && strings.Contains(text, s.message) {
		s.first.Do(func() { s.probe.block(ctx) })
	}
	return s.recordingSink.SendText(ctx, text)
}

func TestCheckoutTrackerCloseWaitsForBlockedDiffSend(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "a.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "a.txt", "one\ntwo\n")

	srv, closeServer := newTrackerServer(t)
	sink := &checkoutShutdownSink{probe: newCheckoutShutdownProbe(t)}
	addConnectedSink(srv, sink)
	srv.RegisterDiffSubscription("diff_close", sink, repo, map[string]any{"mode": "uncommitted"})
	sink.probe.checkClose(t, closeServer)
	if frames := sink.binarySnapshot(); len(frames) != 1 || frames[0][0] != gitdiff.OpcodeBegin {
		t.Fatalf("frames = %d after Close, want only the in-flight Begin", len(frames))
	}
	srv.markWorkingTreeChange(repo)
	srv.flushGitInvalidations(t.Context())
	if got := len(sink.binarySnapshot()); got != 1 {
		t.Fatalf("late frames after Close = %d, want 1", got)
	}
}

func TestCheckoutTrackerCloseWaitsForRefreshBroadcast(t *testing.T) {
	for _, message := range []string{"checkout_status_update", "workspace_update"} {
		t.Run(message, func(t *testing.T) {
			repo := t.TempDir()
			gitInit(t, repo)
			writeRepoFile(t, repo, "a.txt", "one\n")
			gitIn(t, repo, "add", ".")
			gitIn(t, repo, "commit", "-qm", "one")
			srv, closeServer := newTrackerServer(t)
			if _, _, err := srv.store.EnsureWorkspaceForCwd(repo); err != nil {
				t.Fatal(err)
			}
			srv.broadcastCheckoutStatusIfChanged(t.Context(), repo)
			sink := &checkoutShutdownSink{probe: newCheckoutShutdownProbe(t), message: message}
			addConnectedSink(srv, sink)
			writeRepoFile(t, repo, "a.txt", "one\ntwo\n")
			srv.markWorkingTreeChange(repo)
			sink.probe.checkClose(t, closeServer)
			after := sink.count()
			writeRepoFile(t, repo, "a.txt", "one\n")
			srv.broadcastCheckoutStatusIfChanged(t.Context(), repo)
			srv.broadcastWorkspaceForCwd(repo)
			if got := sink.count(); got != after {
				t.Fatalf("sends after Close = %d, want %d", got, after)
			}
		})
	}
}

func TestCheckoutTrackerCloseCancelsAndWaitsForPRRefresh(t *testing.T) {
	srv, closeServer := newTrackerServer(t)
	sink := &recordingSink{}
	addConnectedSink(srv, sink)
	repo := t.TempDir()
	probe := newCheckoutShutdownProbe(t)
	srv.checkoutTracker.resolvePRTarget = func(ctx context.Context, cwd string) *workspace.PRPollTarget {
		probe.block(ctx)
		return nil
	}
	srv.notePRStatusCheckoutChanged(repo)
	probe.checkClose(t, closeServer)
	after := sink.count()
	srv.syncPRStatusTarget(t.Context(), repo)
	if got := sink.count(); got != after {
		t.Fatalf("sends after Close = %d, want %d", got, after)
	}
}

// Subscriptions serialize per subscription, not by a shared stripe: a slow pane cannot block
// registration or delivery of an unrelated pane whose ID hashes to the same byte.
func TestCheckoutTrackerSlowSubscriptionDoesNotBlockUnrelatedSubscription(t *testing.T) {
	repoA := t.TempDir()
	gitInit(t, repoA)
	writeRepoFile(t, repoA, "a.txt", "one\n")
	gitIn(t, repoA, "add", ".")
	gitIn(t, repoA, "commit", "-qm", "one")
	writeRepoFile(t, repoA, "a.txt", "one\ntwo\n")

	repoB := t.TempDir()
	gitInit(t, repoB)
	writeRepoFile(t, repoB, "b.txt", "one\n")
	gitIn(t, repoB, "add", ".")
	gitIn(t, repoB, "commit", "-qm", "one")
	writeRepoFile(t, repoB, "b.txt", "one\ntwo\n")

	subA := "diff_slow_a"
	subB := subA
	for i := 0; i < 100000; i++ {
		candidate := "diff_other_" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + strconv.Itoa(i)
		if sha256.Sum256([]byte(candidate))[0] == sha256.Sum256([]byte(subA))[0] {
			subB = candidate
			break
		}
	}
	if subB == subA {
		t.Fatal("could not construct a colliding subscription id")
	}

	srv, _ := newTrackerServer(t)
	sinkA := &recordingSink{}
	sinkB := &recordingSink{}
	addConnectedSink(srv, sinkA)
	addConnectedSink(srv, sinkB)
	compare := map[string]any{"mode": "uncommitted"}
	srv.RegisterDiffSubscription(subA, sinkA, repoA, compare)
	waitForDiffUpdate(t, sinkA, func(map[string]any) bool { return true })
	baselineA := len(sinkA.binarySnapshot())

	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseSlow := sync.OnceFunc(func() { close(release) })
	defer releaseSlow()
	completedA := make(chan struct{})
	completedB := make(chan struct{})
	finishA := sync.OnceFunc(func() { close(completedA) })
	finishB := sync.OnceFunc(func() { close(completedB) })
	sinkB.onBinary = func(frame []byte) {
		if len(frame) > 0 && frame[0] == gitdiff.OpcodeEnd {
			finishB()
		}
	}
	sinkA.mu.Lock()
	sinkA.onBinary = func(frame []byte) {
		if len(frame) > 0 && frame[0] == gitdiff.OpcodeBegin {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		if len(frame) > 0 && frame[0] == gitdiff.OpcodeEnd {
			finishA()
		}
	}
	sinkA.mu.Unlock()

	writeRepoFile(t, repoA, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(repoA)
	awaitTransportSignal(t, entered, 1, "slow pane starts its second revision")

	registered := make(chan struct{})
	go func() {
		srv.RegisterDiffSubscription(subB, sinkB, repoB, compare)
		close(registered)
	}()
	awaitTransportSignal(t, registered, 1, "unrelated subscription registration")
	awaitTransportSignal(t, completedB, 1, "unrelated pane receives a complete revision")
	if got := diffUpdatePayloads(t, sinkB); len(got) != 1 || addedLines(got[0], "b.txt") != 1 {
		t.Fatalf("unrelated pane did not receive its change while the slow pane was blocked: %v", got)
	}
	releaseSlow()
	awaitTransportSignal(t, completedA, 1, "slow pane finishes its second revision")
	frames := sinkA.binarySnapshot()[baselineA:]
	if len(frames) != 3 || frames[0][0] != gitdiff.OpcodeBegin || frames[1][0] != gitdiff.OpcodeBodies || frames[2][0] != gitdiff.OpcodeEnd {
		t.Fatalf("slow pane delivered %d frames, want one ordered Begin/Bodies/End group", len(frames))
	}
}

// Turning observation off must degrade to no watches without breaking the rest of the tracker
// lifecycle, and Close must still drain its tasks.
func TestCheckoutTrackerWithoutObservationDegradesCleanly(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_FILE_OBSERVATION", "1")
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "a.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")

	srv, closeServer := newTrackerServer(t)
	if _, _, err := srv.store.EnsureWorkspaceForCwd(repo); err != nil {
		t.Fatal(err)
	}
	if release, err := srv.watchCheckoutChanges(repo); err == nil {
		release()
		t.Fatal("a disabled watcher accepted a native subscription")
	}
	sink := addTestClient(srv)
	srv.RegisterDiffSubscription("manual", sink, repo, map[string]any{"mode": "uncommitted"})
	waitForDiffUpdate(t, sink, func(map[string]any) bool { return true })
	writeRepoFile(t, repo, "a.txt", "one\ntwo\n")
	srv.markWorkingTreeChange(repo)
	waitForDiffUpdate(t, sink, func(payload map[string]any) bool { return addedLines(payload, "a.txt") == 1 })
	if err := closeServer(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
