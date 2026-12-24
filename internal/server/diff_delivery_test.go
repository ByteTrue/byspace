package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/gitdiff"
)

func watchDiffEnds(sink *recordingSink) chan struct{} {
	ends := make(chan struct{}, 64)
	sink.mu.Lock()
	sink.onBinary = func(frame []byte) {
		if len(frame) > 0 && frame[0] == gitdiff.OpcodeEnd {
			ends <- struct{}{}
		}
	}
	sink.mu.Unlock()
	return ends
}

func awaitSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-signal:
	case <-timer.C:
		t.Fatalf("timed out waiting for %s", what)
	}
}

func awaitSignalWithin(t *testing.T, signal <-chan struct{}, within time.Duration, what string, onTimeout func()) {
	t.Helper()
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case <-signal:
	case <-timer.C:
		if onTimeout != nil {
			onTimeout()
		}
		t.Fatalf("timed out waiting for %s", what)
	}
}

// awaitDiffPayload consumes completed End frames until the sink's latest assembled revision
// matches.
func awaitDiffPayload(t *testing.T, ends <-chan struct{}, sink *recordingSink, match func(map[string]any) bool, what string) map[string]any {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ends:
			payloads := diffUpdatePayloads(t, sink)
			if len(payloads) > 0 && match(payloads[len(payloads)-1]) {
				return payloads[len(payloads)-1]
			}
		case <-timer.C:
			payloads := diffUpdatePayloads(t, sink)
			t.Fatalf("timed out waiting for %s; got %v", what, payloads)
		}
	}
}

func frameOpcodes(frames [][]byte) []byte {
	out := make([]byte, 0, len(frames))
	for _, frame := range frames {
		if len(frame) > 0 {
			out = append(out, frame[0])
		}
	}
	return out
}

func TestDiffReregisterOnNewSinkReplaysWithoutWaitingForBlockedOldSink(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitSignal(t, anchorEnds, "anchor initial revision")

	oldSink := addTestClient(srv)
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseOld := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseOld)
	var blockedOnce sync.Once
	oldSink.mu.Lock()
	oldSink.onBinary = func(frame []byte) {
		if len(frame) > 0 && frame[0] == gitdiff.OpcodeBegin {
			blockedOnce.Do(func() { close(blocked) })
			<-release
		}
	}
	oldSink.mu.Unlock()

	oldDone := make(chan struct{})
	go func() {
		srv.RegisterDiffSubscription("shared", oldSink, dir, compare)
		close(oldDone)
	}()
	awaitSignal(t, blocked, "old sink blocked in Begin")

	newSink := addTestClient(srv)
	newDone := make(chan struct{})
	go func() {
		srv.RegisterDiffSubscription("shared", newSink, dir, compare)
		close(newDone)
	}()
	awaitSignalWithin(t, newDone, 5*time.Second, "new sink replay while old sink stays blocked", func() {
		releaseOld()
		<-oldDone
	})

	framesNew := newSink.binarySnapshot()
	if len(framesNew) != 3 {
		t.Fatalf("new sink frames = %d, want Begin/Bodies/End; opcodes=%v", len(framesNew), frameOpcodes(framesNew))
	}
	want := []byte{gitdiff.OpcodeBegin, gitdiff.OpcodeBodies, gitdiff.OpcodeEnd}
	for i, opcode := range want {
		if framesNew[i][0] != opcode {
			t.Fatalf("new sink frame %d opcode = %d, want %d", i, framesNew[i][0], opcode)
		}
	}
	payloadsNew := diffPayloadsFromFrames(t, framesNew)
	if len(payloadsNew) != 1 || addedLines(payloadsNew[0], "a.txt") != 1 {
		t.Fatalf("new sink payloads = %v, want the committed revision", payloadsNew)
	}

	releaseOld()
	awaitSignal(t, oldDone, "old registration returns after release")
	framesOld := oldSink.binarySnapshot()
	if len(framesOld) != 1 || framesOld[0][0] != gitdiff.OpcodeBegin {
		t.Fatalf("old sink frames = %d (%v), want only the blocked Begin", len(framesOld), frameOpcodes(framesOld))
	}
	srv.UnregisterDiffSubscription("shared")
}

// A slow sink keeps at most one pending revision. Skipping revisions must still send every body
// the pane missed, including a file deleted and re-added while the sink was blocked.
func TestDiffSlowSinkCoalescesBoundedBacklogWithoutLosingChanges(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")
	writeRepoFile(t, dir, "b.txt", "b1\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	slow := addTestClient(srv)
	anchor := addTestClient(srv)

	slowEnds := make(chan struct{}, 64)
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSlow := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseSlow)
	var blockedOnce sync.Once
	slow.mu.Lock()
	slow.onBinary = func(frame []byte) {
		if len(frame) == 0 {
			return
		}
		switch frame[0] {
		case gitdiff.OpcodeBegin:
			var header gitdiff.BeginHeader
			if json.Unmarshal(frame[2+int(frame[1]):], &header) != nil || header.Revision != 2 {
				return
			}
			blockedOnce.Do(func() { close(blocked) })
			<-release
		case gitdiff.OpcodeEnd:
			slowEnds <- struct{}{}
		}
	}
	slow.mu.Unlock()
	anchorEnds := watchDiffEnds(anchor)

	srv.RegisterDiffSubscription("slow", slow, dir, compare)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 1 && addedLines(payload, "b.txt") == 1
	}, "anchor initial revision")
	awaitSignal(t, slowEnds, "slow initial revision")
	baselineSlow := len(slow.binarySnapshot())

	// Revision 2 changes a.txt and blocks the slow sink in Begin.
	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(dir)
	awaitSignal(t, blocked, "slow revision 2 Begin")
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 2 && addedLines(payload, "b.txt") == 1
	}, "anchor revision 2")

	// Revision 3 deletes b.txt while the slow sender is still blocked.
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 2 && addedLines(payload, "b.txt") == 0
	}, "anchor revision 3")

	// Revision 4 re-adds b.txt with new content.
	writeRepoFile(t, dir, "b.txt", "b\nnew\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 2 && addedLines(payload, "b.txt") == 2
	}, "anchor revision 4")

	// Revision 5 changes only a.txt; b.txt still carries revision 4's body relative to revision 3.
	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\nfour\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 3 && addedLines(payload, "b.txt") == 2
	}, "anchor revision 5")

	releaseSlow()
	awaitSignal(t, slowEnds, "slow revision 2 completes")
	awaitSignal(t, slowEnds, "slow coalesced pending revision completes")

	// Revision 6 is a barrier: once it arrives, every earlier queued revision has already been
	// resolved. A bounded sender sends at most the in-flight revision, the coalesced revision and
	// this barrier.
	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\nfour\nfive\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 4 && addedLines(payload, "b.txt") == 2
	}, "anchor revision 6")
	final := awaitDiffPayload(t, slowEnds, slow, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 4 && addedLines(payload, "b.txt") == 2
	}, "slow final revision")
	if len(final["files"].([]any)) != 2 {
		t.Fatalf("final files = %v, want a.txt and the re-added b.txt", final["files"])
	}
	frames := slow.binarySnapshot()[baselineSlow:]
	if len(frames) > 9 {
		t.Fatalf("slow sink received %d frames for six revisions, want at most three frame groups; opcodes=%v", len(frames), frameOpcodes(frames))
	}
	srv.UnregisterDiffSubscription("slow")
	srv.UnregisterDiffSubscription("anchor")
}

func TestDiffRegistrationWithAlreadyCanceledContextExitsWithoutSending(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitSignal(t, anchorEnds, "anchor warmed comparison")

	sink := addTestClient(srv)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	raw := request(t, map[string]any{
		"type": "subscribe_checkout_diff_request", "requestId": "canceled",
		"subscriptionId": "canceled_sub", "cwd": dir, "compare": compare,
	})
	srv.handleSubscribeCheckoutDiff(ctx, sink, raw)

	if frames := sink.binarySnapshot(); len(frames) != 0 {
		t.Fatalf("canceled registration sent %d binary frames, want none", len(frames))
	}
	if got := sink.count(); got != 0 {
		t.Fatalf("canceled registration sent %d text messages, want none", got)
	}
}

type cancelAwareBlockingSink struct {
	recordingSink
	started  chan struct{}
	canceled chan struct{}
	start    sync.Once
	finish   sync.Once
}

func (s *cancelAwareBlockingSink) SendBinary(ctx context.Context, _ []byte) error {
	s.start.Do(func() { close(s.started) })
	<-ctx.Done()
	s.finish.Do(func() { close(s.canceled) })
	return ctx.Err()
}

func TestDiffRegistrationCancelStopsBlockedReplay(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitSignal(t, anchorEnds, "anchor warmed comparison")

	sink := &cancelAwareBlockingSink{started: make(chan struct{}), canceled: make(chan struct{})}
	addConnectedSink(srv, sink)
	t.Cleanup(func() { srv.checkoutTracker.stop() })
	ctx, cancel := context.WithCancel(t.Context())
	raw := request(t, map[string]any{
		"type": "subscribe_checkout_diff_request", "requestId": "replay",
		"subscriptionId": "registration_cancel", "cwd": dir, "compare": compare,
	})
	handlerDone := make(chan struct{})
	go func() {
		srv.handleSubscribeCheckoutDiff(ctx, sink, raw)
		close(handlerDone)
	}()
	awaitSignal(t, sink.started, "replay send starts")
	cancel()
	awaitSignalWithin(t, handlerDone, 5*time.Second, "registration returns after RPC ctx cancel", func() {
		srv.checkoutTracker.stop()
	})
	awaitSignalWithin(t, sink.canceled, 5*time.Second, "blocked replay send canceled", func() {
		srv.checkoutTracker.stop()
	})
}

func TestCheckoutTrackerCloseCancelsReplayWithLiveRegistrationContext(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv, closeServer := newShutdownTestServer(t)
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitSignal(t, anchorEnds, "anchor warmed comparison")

	sink := &cancelAwareBlockingSink{started: make(chan struct{}), canceled: make(chan struct{})}
	addConnectedSink(srv, sink)
	raw := request(t, map[string]any{
		"type": "subscribe_checkout_diff_request", "requestId": "replay",
		"subscriptionId": "registration_close", "cwd": dir, "compare": compare,
	})
	handlerDone := make(chan struct{})
	go func() {
		srv.handleSubscribeCheckoutDiff(context.Background(), sink, raw)
		close(handlerDone)
	}()
	awaitSignal(t, sink.started, "replay send starts")
	closed := make(chan error, 1)
	go func() { closed <- closeServer() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Close returns")
	}
	awaitSignal(t, handlerDone, "registration returns after Close")
	awaitSignal(t, sink.canceled, "replay send canceled by Close")
}

func TestDiffPollDisconnectedSinkKeepsReplacementSender(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitSignal(t, anchorEnds, "anchor initial revision")

	oldSink := addTestClient(srv)
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseOld := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseOld)
	var blockedOnce sync.Once
	oldSink.mu.Lock()
	oldSink.onBinary = func(frame []byte) {
		if len(frame) > 0 && frame[0] == gitdiff.OpcodeBegin {
			blockedOnce.Do(func() { close(blocked) })
			<-release
		}
	}
	oldSink.mu.Unlock()
	oldDone := make(chan struct{})
	go func() {
		srv.RegisterDiffSubscription("shared", oldSink, dir, compare)
		close(oldDone)
	}()
	awaitSignal(t, blocked, "old sink blocked in Begin")

	newSink := addTestClient(srv)
	newEnds := watchDiffEnds(newSink)
	srv.RegisterDiffSubscription("shared", newSink, dir, compare)
	awaitSignal(t, newEnds, "new sink initial replay")

	removeTestClient(srv, oldSink)
	srv.PollSubscriptionsOnce(t.Context())

	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, newEnds, newSink, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 2
	}, "replacement subscription update after poll")

	releaseOld()
	awaitSignal(t, oldDone, "old registration returns after canceled sender unblocks")
	if frames := oldSink.binarySnapshot(); len(frames) != 1 || frames[0][0] != gitdiff.OpcodeBegin {
		t.Fatalf("old sink frames = %d (%v), want only the blocked Begin", len(frames), frameOpcodes(frames))
	}
	srv.UnregisterDiffSubscription("shared")
	srv.UnregisterDiffSubscription("anchor")
}

type cancelOnEndSink struct {
	recordingSink
	cancel context.CancelFunc
	ends   chan struct{}
}

func (s *cancelOnEndSink) SendBinary(ctx context.Context, data []byte) error {
	if err := s.recordingSink.SendBinary(ctx, data); err != nil {
		return err
	}
	if len(data) > 0 && data[0] == gitdiff.OpcodeEnd {
		s.cancel()
		s.ends <- struct{}{}
	}
	return nil
}

func TestDiffSharedFactsRefreshSurvivesCanceledPaneContext(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	ctxA, cancelA := context.WithCancel(t.Context())
	statusUpdates := make(chan struct{}, 4)
	sinkA := &cancelOnEndSink{cancel: cancelA, ends: make(chan struct{}, 4)}
	sinkA.mu.Lock()
	sinkA.onText = func(text string) {
		if strings.Contains(text, "checkout_status_update") {
			select {
			case statusUpdates <- struct{}{}:
			default:
			}
		}
	}
	sinkA.mu.Unlock()
	addConnectedSink(srv, sinkA)
	raw := request(t, map[string]any{
		"type": "subscribe_checkout_diff_request", "requestId": "facts",
		"subscriptionId": "facts_a", "cwd": dir, "compare": compare,
	})
	srv.handleSubscribeCheckoutDiff(ctxA, sinkA, raw)
	awaitSignal(t, sinkA.ends, "diff revision delivered to canceling pane")
	awaitSignal(t, statusUpdates, "shared checkout status refresh after pane context cancellation")
	srv.UnregisterDiffSubscription("facts_a")
}

type doneSignalContext struct {
	context.Context
	doneCalled chan struct{}
	once       sync.Once
}

func (c *doneSignalContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.doneCalled) })
	return c.Context.Done()
}

// A replay waiting behind an active revision must keep its completion waiter when a newer
// revision coalesces into the pending slot.
func TestDiffCoalescedReplayKeepsReplayDone(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 1
	}, "anchor initial revision")

	sink := addTestClient(srv)
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseOld := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseOld)
	sinkEnds := make(chan struct{}, 16)
	var blockedOnce sync.Once
	sink.mu.Lock()
	sink.onBinary = func(frame []byte) {
		if len(frame) == 0 {
			return
		}
		if frame[0] == gitdiff.OpcodeEnd {
			sinkEnds <- struct{}{}
			return
		}
		if frame[0] == gitdiff.OpcodeBegin {
			blockedOnce.Do(func() {
				close(blocked)
				<-release
			})
		}
	}
	sink.mu.Unlock()

	oldDone := make(chan struct{})
	go func() {
		srv.RegisterDiffSubscription("shared", sink, dir, compare)
		close(oldDone)
	}()
	awaitSignal(t, blocked, "old generation blocked in Begin")

	ctx := &doneSignalContext{Context: t.Context(), doneCalled: make(chan struct{})}
	newDone := make(chan struct{})
	go func() {
		srv.registerDiffSubscription(ctx, "shared", sink, dir, compare)
		close(newDone)
	}()
	awaitSignal(t, ctx.doneCalled, "replacement registration waiting for replay")

	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 2
	}, "anchor revision 2")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\nfour\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 3
	}, "anchor revision 3")

	releaseOld()
	awaitSignal(t, oldDone, "old generation registration finishes")
	awaitSignal(t, newDone, "coalesced replacement replay completes")

	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\nfour\nfive\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 4
	}, "anchor revision 4")
	awaitDiffPayload(t, sinkEnds, sink, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 4
	}, "replacement subscription receives revision 4")
	srv.UnregisterDiffSubscription("shared")
	srv.UnregisterDiffSubscription("anchor")
}

func TestDiffDelayedUnsubscribeFromOldSinkKeepsReplacement(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeRepoFile(t, dir, "a.txt", "one\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-qm", "one")
	writeRepoFile(t, dir, "a.txt", "one\ntwo\n")

	srv := newTestServer(t, t.TempDir())
	compare := map[string]any{"mode": "uncommitted"}
	anchor := addTestClient(srv)
	anchorEnds := watchDiffEnds(anchor)
	srv.RegisterDiffSubscription("anchor", anchor, dir, compare)
	awaitDiffPayload(t, anchorEnds, anchor, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 1
	}, "anchor initial revision")

	oldSink := addTestClient(srv)
	oldEnds := watchDiffEnds(oldSink)
	srv.RegisterDiffSubscription("shared", oldSink, dir, compare)
	awaitSignal(t, oldEnds, "old sink initial replay")

	newSink := addTestClient(srv)
	newEnds := watchDiffEnds(newSink)
	srv.RegisterDiffSubscription("shared", newSink, dir, compare)
	awaitSignal(t, newEnds, "new sink initial replay")

	raw := request(t, map[string]any{"type": "unsubscribe_checkout_diff_request", "subscriptionId": "shared"})
	srv.handleGitParityOps(t.Context(), oldSink, "unsubscribe_checkout_diff_request", raw)

	writeRepoFile(t, dir, "a.txt", "one\ntwo\nthree\n")
	srv.markWorkingTreeChange(dir)
	awaitDiffPayload(t, newEnds, newSink, func(payload map[string]any) bool {
		return addedLines(payload, "a.txt") == 2
	}, "replacement sink update after stale unsubscribe")
	srv.UnregisterDiffSubscription("shared")
	srv.UnregisterDiffSubscription("anchor")
}
