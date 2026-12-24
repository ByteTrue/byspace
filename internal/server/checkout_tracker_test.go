package server

import (
	"context"
	"crypto/sha256"
	"path/filepath"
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
	served := make(chan struct{})
	go func() {
		defer close(served)
		srv.serveSessionOnSinkGreeted(t.Context(), sink, func(context.Context) (e2ee.Frame, error) {
			if frame == nil {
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
	awaitTransportSignal(t, served, 1, "second client finishes disconnecting")
	waitForSinkReleased(t, srv, sink)
}

// Close cancels a blocked subscription send and waits for the real send attempt to return. No
// frame may reach the sink after Close returns.
func TestCheckoutTrackerCloseWaitsForBlockedDiffSend(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "a.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")
	writeRepoFile(t, repo, "a.txt", "one\ntwo\n")

	srv, closeServer := newTrackerServer(t)
	sink := &recordingSink{}
	addConnectedSink(srv, sink)
	entered := make(chan struct{})
	release := make(chan struct{})
	var block sync.Once
	sink.onBinary = func(frame []byte) {
		if len(frame) == 0 || frame[0] != gitdiff.OpcodeBegin {
			return
		}
		block.Do(func() {
			close(entered)
			<-release
		})
	}
	srv.RegisterDiffSubscription("diff_close", sink, repo, map[string]any{"mode": "uncommitted"})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("initial diff delivery never reached the sink")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- closeServer() }()
	select {
	case err := <-closeDone:
		close(release)
		t.Fatalf("Close returned before the in-flight send completed: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the send was released")
	}
	afterClose := len(sink.binarySnapshot())
	if afterClose != 1 {
		t.Fatalf("frames = %d after Close, want only the in-flight first frame", afterClose)
	}
	writeRepoFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(repo)
	time.Sleep(300 * time.Millisecond)
	if got := len(sink.binarySnapshot()); got != afterClose {
		t.Fatalf("late frames after Close = %d, want %d", got, afterClose)
	}
}

// Close waits for a refresh task already executing its network broadcast, and cancellation stops
// git invalidation from publishing anything afterwards.
func TestCheckoutTrackerCloseWaitsForRefreshBroadcast(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	writeRepoFile(t, repo, "a.txt", "one\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-qm", "one")

	srv, closeServer := newTrackerServer(t)
	sink := &recordingSink{}
	addConnectedSink(srv, sink)
	srv.broadcastCheckoutStatusIfChanged(context.Background(), repo)

	entered := make(chan struct{})
	release := make(chan struct{})
	var block sync.Once
	sink.mu.Lock()
	sink.onText = func(text string) {
		if !strings.Contains(text, "checkout_status_update") {
			return
		}
		block.Do(func() {
			close(entered)
			<-release
		})
	}
	sink.mu.Unlock()

	writeRepoFile(t, repo, "a.txt", "one\ntwo\n")
	srv.markWorkingTreeChange(repo)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh never reached the broadcast")
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- closeServer() }()
	select {
	case err := <-closeDone:
		close(release)
		t.Fatalf("Close returned before the refresh broadcast completed: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the refresh broadcast was released")
	}
	after := sink.count()
	writeRepoFile(t, repo, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(repo)
	time.Sleep(400 * time.Millisecond)
	if got := sink.count(); got != after {
		t.Fatalf("sends after Close = %d, want %d", got, after)
	}
}

// Close cancels and waits for a blocking PR target refresh task before returning.
func TestCheckoutTrackerCloseCancelsAndWaitsForPRRefresh(t *testing.T) {
	srv, closeServer := newTrackerServer(t)
	sink := &recordingSink{}
	addConnectedSink(srv, sink)
	repo := t.TempDir()
	entered := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	srv.checkoutTracker.resolvePRTarget = func(ctx context.Context, cwd string) *workspace.PRPollTarget {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return nil
	}
	srv.notePRStatusCheckoutChanged(repo)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("PR refresh task never started")
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- closeServer() }()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("Close did not cancel the PR refresh context")
	}
	select {
	case err := <-closeDone:
		close(release)
		t.Fatalf("Close returned before the PR refresh task finished: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the PR refresh task was released")
	}
	after := sink.count()
	time.Sleep(200 * time.Millisecond)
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
		candidate := "diff_other_" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + itoaForTest(i)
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
	released := false
	releaseSlow := func() {
		if !released {
			released = true
			close(release)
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
	}
	sinkA.mu.Unlock()

	writeRepoFile(t, repoA, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(repoA)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("slow pane never started its second revision")
	}

	registered := make(chan struct{})
	go func() {
		srv.RegisterDiffSubscription(subB, sinkB, repoB, compare)
		close(registered)
	}()
	select {
	case <-registered:
	case <-time.After(2 * time.Second):
		releaseSlow()
		t.Fatal("registration of an unrelated pane blocked behind a slow send")
	}
	updateDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(updateDeadline) {
		if len(diffUpdatePayloads(t, sinkB)) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := diffUpdatePayloads(t, sinkB); len(got) == 0 {
		releaseSlow()
		t.Fatal("unrelated pane never received its update while the slow pane was blocked")
	}
	releaseSlow()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(sinkA.binarySnapshot()) >= baselineA+3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	frames := sinkA.binarySnapshot()[baselineA:]
	if len(frames) != 3 || frames[0][0] != gitdiff.OpcodeBegin || frames[1][0] != gitdiff.OpcodeBodies || frames[2][0] != gitdiff.OpcodeEnd {
		t.Fatalf("slow pane delivered %d frames, want one ordered Begin/Bodies/End group", len(frames))
	}
}

func itoaForTest(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [24]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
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
	if srv.observation != nil {
		t.Fatal("observation should be off with BYSPACE_DISABLE_FILE_OBSERVATION=1")
	}
	addConnectedSink(srv, &recordingSink{})
	observer := newCheckoutObserver(srv)
	observer.reconcile()
	if len(observer.watches) != 0 {
		t.Fatalf("watches = %d without observation", len(observer.watches))
	}
	observer.pollDegraded()
	srv.markWorkingTreeChange(repo)
	if err := closeServer(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
