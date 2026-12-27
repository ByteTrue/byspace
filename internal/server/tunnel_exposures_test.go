package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type orderedTestProvider struct {
	id   string
	open func(ctx context.Context, id string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error)
}

func (p *orderedTestProvider) ID() string          { return p.id }
func (p *orderedTestProvider) PluginID() string    { return "builtin" }
func (p *orderedTestProvider) Label() string       { return "Ordered Test" }
func (p *orderedTestProvider) Description() string { return "" }
func (p *orderedTestProvider) DocsURL() string     { return "" }
func (p *orderedTestProvider) Status(context.Context) map[string]any {
	return map[string]any{"status": "available"}
}
func (p *orderedTestProvider) Open(ctx context.Context, id string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	return p.open(ctx, id, target, events)
}

type noopTunnelHandle struct{}

func (noopTunnelHandle) Close() error { return nil }

type scriptedCloseTunnelHandle struct {
	mu         sync.Mutex
	calls      int
	failCalls  int
	failErr    error
	closed     bool
	entered    chan struct{}
	release    chan struct{}
	gateCalls  int
	gatedCalls int
}

func (h *scriptedCloseTunnelHandle) Close() error {
	h.mu.Lock()
	h.calls++
	call := h.calls
	fail := call <= h.failCalls
	failErr := h.failErr
	entered := h.entered
	release := h.release
	gateCalls := h.gateCalls
	h.mu.Unlock()
	if fail {
		return failErr
	}
	if entered != nil && gateCalls > 0 && call >= gateCalls {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	return nil
}

func (h *scriptedCloseTunnelHandle) snapshot() (int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls, h.closed
}

func waitForTunnelExposureState(t *testing.T, events <-chan tunnelManagerEvent, state string) tunnelManagerEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case event := <-events:
			if event.Kind != "exposure.changed" || event.Exposure == nil {
				continue
			}
			if got, _ := event.Exposure["state"].(string); got == state {
				return event
			}
		case <-deadline:
			t.Fatalf("timed out waiting for exposure state %q", state)
		}
	}
}

func openTestTunnelExposure(t *testing.T, manager *tunnelExposureManager, providerID, exposureID string) {
	t.Helper()
	if _, err := manager.open(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{providerID: providerID, host: "127.0.0.1", port: 3000, id: exposureID}); err != nil {
		t.Fatal(err)
	}
}

func waitForTunnelEvents(t *testing.T, events <-chan tunnelManagerEvent, count int) []tunnelManagerEvent {
	t.Helper()
	out := make([]tunnelManagerEvent, 0, count)
	deadline := time.After(3 * time.Second)
	for len(out) < count {
		select {
		case event := <-events:
			out = append(out, event)
		case <-deadline:
			t.Fatalf("timed out waiting for %d events, got %d: %+v", count, len(out), out)
		}
	}
	return out
}

func TestTunnelExposureEventsAreSerializedInOrder(t *testing.T) {
	manager := newTunnelExposureManager()
	t.Cleanup(func() { _ = manager.close() })
	provider := &orderedTestProvider{
		id: "ordered",
		open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			events.OnEvent("ready", "https://ordered.example.test", "ephemeral", "", "")
			events.OnEvent("reconnecting", "", "", "retrying", "")
			events.OnEvent("ready", "https://ordered.example.test", "ephemeral", "", "")
			return noopTunnelHandle{}, nil
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	events := make(chan tunnelManagerEvent, 16)
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var mu sync.Mutex
	var states []string
	manager.subscribe(func(event tunnelManagerEvent) {
		if event.Kind != "exposure.changed" || event.Exposure == nil {
			return
		}
		current := inFlight.Add(1)
		for {
			seen := maxInFlight.Load()
			if current <= seen || maxInFlight.CompareAndSwap(seen, current) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		state, _ := event.Exposure["state"].(string)
		mu.Lock()
		states = append(states, state)
		mu.Unlock()
		inFlight.Add(-1)
		events <- event
	})
	if _, err := manager.open(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{providerID: "ordered", host: "127.0.0.1", port: 3000, id: "ordered-exposure"}); err != nil {
		t.Fatal(err)
	}
	got := waitForTunnelEvents(t, events, 4)
	if maxInFlight.Load() != 1 {
		t.Fatalf("event listener saw %d concurrent deliveries, want serialized delivery", maxInFlight.Load())
	}
	wantStates := []string{"connecting", "ready", "reconnecting", "ready"}
	mu.Lock()
	defer mu.Unlock()
	if len(states) != len(wantStates) {
		t.Fatalf("states = %v, want %v (events=%+v)", states, wantStates, got)
	}
	for i := range wantStates {
		if states[i] != wantStates[i] {
			t.Fatalf("states = %v, want %v", states, wantStates)
		}
	}
}

type blockingCloseTunnelHandle struct {
	entered     chan struct{}
	enteredOnce sync.Once
	release     chan struct{}
	releaseOnce sync.Once
	closeErr    error

	mu        sync.Mutex
	calls     int
	active    int
	maxActive int
}

func newBlockingCloseTunnelHandle(closeErr error) *blockingCloseTunnelHandle {
	return &blockingCloseTunnelHandle{
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		closeErr: closeErr,
	}
}

func (h *blockingCloseTunnelHandle) Close() error {
	h.mu.Lock()
	h.calls++
	h.active++
	if h.active > h.maxActive {
		h.maxActive = h.active
	}
	release := h.release
	h.mu.Unlock()
	h.enteredOnce.Do(func() { close(h.entered) })
	<-release
	h.mu.Lock()
	h.active--
	h.mu.Unlock()
	return h.closeErr
}

func (h *blockingCloseTunnelHandle) unblock() {
	h.releaseOnce.Do(func() { close(h.release) })
}

func (h *blockingCloseTunnelHandle) snapshot() (calls, maxActive int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls, h.maxActive
}

type tunnelCloseOutcome struct {
	closed bool
	err    error
}

func TestTunnelExposureCloseCancellationLeavesCleanupOwnedByManager(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		handle := newBlockingCloseTunnelHandle(nil)
		defer handle.unblock()
		provider := &orderedTestProvider{
			id: "cancel-close",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				return handle, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		openTestTunnelExposure(t, manager, "cancel-close", "cancel-exposure")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		firstDone := make(chan tunnelCloseOutcome, 1)
		go func() {
			closed, err := manager.closeExposure(ctx, "cancel-exposure")
			firstDone <- tunnelCloseOutcome{closed: closed, err: err}
		}()
		<-handle.entered
		cancel()
		select {
		case outcome := <-firstDone:
			if outcome.closed || !errors.Is(outcome.err, context.Canceled) {
				t.Fatalf("canceled closeExposure = %+v, want context.Canceled without claiming closed", outcome)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("canceled closeExposure kept waiting on the blocked handle Close")
		}
		if len(manager.listExposures()) != 1 {
			t.Fatal("canceling the caller removed the exposure while its cleanup was still running")
		}

		shutdownDone := make(chan error, 1)
		go func() { shutdownDone <- manager.close() }()
		synctest.Wait()
		select {
		case err := <-shutdownDone:
			t.Fatalf("manager close returned while the owned cleanup was still blocked: %v", err)
		default:
		}

		handle.unblock()
		select {
		case err := <-shutdownDone:
			if err != nil {
				t.Fatalf("manager close error = %v, want nil", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("manager close did not finish after the owned cleanup completed")
		}
		calls, maxActive := handle.snapshot()
		if calls != 1 || maxActive != 1 {
			t.Fatalf("handle Close calls=%d maxConcurrent=%d, want one serialized cleanup", calls, maxActive)
		}
		if len(manager.listExposures()) != 0 {
			t.Fatalf("exposures after completed cleanup = %+v, want none", manager.listExposures())
		}
	})
}

func TestTunnelExposureShutdownJoinsOwnedCleanupWithCanceledWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		closeErr := errors.New("owned cleanup failed")
		handle := newBlockingCloseTunnelHandle(closeErr)
		defer handle.unblock()
		provider := &orderedTestProvider{
			id: "join-close",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				return handle, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		openTestTunnelExposure(t, manager, "join-close", "join-exposure")

		shutdownDone := make(chan error, 1)
		go func() { shutdownDone <- manager.close() }()
		select {
		case <-handle.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown never entered handle Close")
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		waiterDone := make(chan error, 1)
		go func() {
			_, err := manager.closeExposure(ctx, "join-exposure")
			waiterDone <- err
		}()
		synctest.Wait()
		cancel()
		select {
		case err := <-waiterDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled waiter error = %v, want context.Canceled", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("canceled waiter kept waiting on the owned cleanup")
		}
		synctest.Wait()
		select {
		case err := <-shutdownDone:
			t.Fatalf("manager close bypassed the owned cleanup: %v", err)
		default:
		}

		handle.unblock()
		select {
		case err := <-shutdownDone:
			if !errors.Is(err, closeErr) {
				t.Fatalf("manager close error = %v, want %v", err, closeErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("manager close did not finish after owned cleanup release")
		}
		calls, maxActive := handle.snapshot()
		if calls != 1 || maxActive != 1 {
			t.Fatalf("handle Close calls=%d maxConcurrent=%d, want the single owned cleanup", calls, maxActive)
		}
	})
}

func TestTunnelExposureCloseRPCHandlerReturnsOnCancellation(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	handle := newBlockingCloseTunnelHandle(nil)
	t.Cleanup(handle.unblock)
	provider := &orderedTestProvider{
		id: "rpc-cancel-close",
		open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			return handle, nil
		},
	}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	openTestTunnelExposure(t, srv.tunnelManager, "rpc-cancel-close", "rpc-cancel")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &recordingSink{}
	raw := json.RawMessage(`{"type":"tunnel.exposure.close.request","requestId":"req-close","exposureId":"rpc-cancel"}`)
	handlerDone := make(chan struct{})
	go func() {
		srv.handleTunnelExposureClose(ctx, sink, raw)
		close(handlerDone)
	}()
	t.Cleanup(func() {
		handle.unblock()
		select {
		case <-handlerDone:
		case <-time.After(5 * time.Second):
		}
	})
	select {
	case <-handle.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("RPC close never entered handle Close")
	}
	cancel()
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("RPC close handler kept waiting after request cancellation")
	}
	if sink.count() != 0 {
		t.Fatalf("canceled RPC close wrote %d frames, want none", sink.count())
	}
	handle.unblock()
	if err := srv.tunnelManager.close(); err != nil {
		t.Fatalf("manager close error = %v, want nil", err)
	}
	calls, maxActive := handle.snapshot()
	if calls != 1 || maxActive != 1 {
		t.Fatalf("handle Close calls=%d maxConcurrent=%d, want one cleanup", calls, maxActive)
	}
}

func TestTunnelExposureNaturalCloseFailureStaysRetryableAndIgnoresLateCallbacks(t *testing.T) {
	manager := newTunnelExposureManager()
	t.Cleanup(func() { _ = manager.close() })
	handle := &scriptedCloseTunnelHandle{}
	var providerEvents tunnelExposureProviderEvents
	provider := &orderedTestProvider{
		id: "natural-cleanup-failed",
		open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			providerEvents = events
			return handle, nil
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	events := make(chan tunnelManagerEvent, 16)
	manager.subscribe(func(event tunnelManagerEvent) {
		if event.Kind == "exposure.changed" && event.Exposure != nil {
			events <- event
		}
	})
	openTestTunnelExposure(t, manager, "natural-cleanup-failed", "natural-failure")
	<-events

	providerEvents.OnEvent("ready", "https://natural.example.test", "ephemeral", "", "")
	waitForTunnelExposureState(t, events, "ready")
	failure := "Tunnel process exited but its process tree could not be shut down: process tree still alive after forced shutdown"
	providerEvents.OnCloseFailed(failure)
	failedEvent := waitForTunnelExposureState(t, events, "error")
	if message, _ := failedEvent.Exposure["error"].(string); message != failure {
		t.Fatalf("close-failed error = %q, want %q", message, failure)
	}
	if current := manager.getExposure("natural-failure"); current == nil || current["state"] != "error" || current["error"] != failure {
		t.Fatalf("exposure after cleanup failure = %+v, want visible retryable error", current)
	}

	providerEvents.OnEvent("ready", "https://late.example.test", "ephemeral", "", "")
	providerEvents.OnClosed("late process exit")
	if current := manager.getExposure("natural-failure"); current == nil || current["state"] != "error" || current["error"] != failure {
		t.Fatalf("late provider callbacks replaced cleanup failure: %+v", current)
	}

	closed, err := manager.closeExposure(context.Background(), "natural-failure")
	if !closed || err != nil {
		t.Fatalf("retry close after cleanup failure = (closed=%v, err=%v), want success", closed, err)
	}
	if calls, handleClosed := handle.snapshot(); calls != 1 || !handleClosed {
		t.Fatalf("handle after retry calls=%d closed=%v, want one successful close", calls, handleClosed)
	}
	if manager.getExposure("natural-failure") != nil {
		t.Fatal("successful retry left the exposure listed")
	}
}

func TestTunnelExposureOpenFailureEmitsFinalErrorSnapshot(t *testing.T) {
	manager := newTunnelExposureManager()
	t.Cleanup(func() { _ = manager.close() })
	provider := &orderedTestProvider{
		id: "failing",
		open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			events.OnEvent("error", "", "", "", "provider failed early")
			return nil, errors.New("provider failed early")
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	events := make(chan tunnelManagerEvent, 16)
	manager.subscribe(func(event tunnelManagerEvent) {
		if event.Kind == "exposure.changed" && event.Exposure != nil {
			events <- event
		}
	})
	changed := make(chan struct{}, 4)
	manager.addListener(func() { changed <- struct{}{} })
	if _, err := manager.open(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{providerID: "failing", host: "127.0.0.1", port: 3000, id: "failed-exposure"}); err == nil || err.code != "open_failed" {
		t.Fatalf("open error = %+v, want open_failed", err)
	}
	if manager.getExposure("failed-exposure") != nil {
		t.Fatal("failed exposure must not remain listed")
	}
	// connecting, provider error notification, and the final open-failure snapshot.
	got := waitForTunnelEvents(t, events, 3)
	final := got[len(got)-1]
	if final.ExposureID != "failed-exposure" || final.Exposure["state"] != "error" {
		t.Fatalf("final event = %+v, want error snapshot for failed-exposure", final.Exposure)
	}
	if message, _ := final.Exposure["error"].(string); message != "provider failed early" {
		t.Fatalf("final error = %q, want provider failure", message)
	}
	if final.Error != "provider failed early" {
		t.Fatalf("event error = %q, want provider failure", final.Error)
	}
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("failed open never notified changed listeners")
	}
}

func TestTunnelExposureCloseFailureStaysVisibleAndRetries(t *testing.T) {
	manager := newTunnelExposureManager()
	t.Cleanup(func() { _ = manager.close() })
	closeErr := errors.New("process tree still alive after forced shutdown")
	handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: closeErr, entered: make(chan struct{}, 1), release: make(chan struct{}), gateCalls: 1}
	var providerEvents *tunnelExposureProviderEvents
	provider := &orderedTestProvider{
		id: "close-retry",
		open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			providerEvents = &events
			return handle, nil
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	events := make(chan tunnelManagerEvent, 16)
	manager.subscribe(func(event tunnelManagerEvent) {
		if event.Kind == "exposure.changed" && event.Exposure != nil {
			events <- event
		}
	})
	openTestTunnelExposure(t, manager, "close-retry", "retry-exposure")
	<-events

	closed, err := manager.closeExposure(context.Background(), "retry-exposure")
	if closed || !errors.Is(err, closeErr) {
		t.Fatalf("failed close = (closed=%v, err=%v), want visible close failure", closed, err)
	}
	if calls, handleClosed := handle.snapshot(); calls != 1 || handleClosed {
		t.Fatalf("handle after failed close calls=%d closed=%v, want calls=1 closed=false", calls, handleClosed)
	}
	exposure := manager.getExposure("retry-exposure")
	if exposure == nil {
		t.Fatal("failed close removed the retryable exposure")
	}
	if exposure["state"] != "error" || !strings.Contains(exposure["error"].(string), closeErr.Error()) {
		t.Fatalf("failed close exposure = %+v, want visible error state", exposure)
	}
	errorEvent := waitForTunnelExposureState(t, events, "error")
	if message, _ := errorEvent.Exposure["error"].(string); !strings.Contains(message, closeErr.Error()) {
		t.Fatalf("error event message = %q, want %q", message, closeErr.Error())
	}
	providerEvents.OnClosed("process exited")
	if manager.getExposure("retry-exposure") == nil {
		t.Fatal("provider close callback dropped the retryable exposure after a failed close")
	}

	type closeResult struct {
		closed bool
		err    error
	}
	result := make(chan closeResult, 1)
	go func() {
		closed, err := manager.closeExposure(context.Background(), "retry-exposure")
		result <- closeResult{closed: closed, err: err}
	}()
	select {
	case <-handle.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("retry never entered handle Close")
	}
	if current := manager.getExposure("retry-exposure"); current == nil {
		t.Fatal("exposure was removed before the retry handle Close completed")
	} else if current["state"] != "error" {
		t.Fatalf("exposure state while closing = %v, want visible error until Close succeeds", current["state"])
	}
	close(handle.release)
	retry := <-result
	if !retry.closed || retry.err != nil {
		t.Fatalf("retry close = %+v, want success", retry)
	}
	if calls, handleClosed := handle.snapshot(); calls != 2 || !handleClosed {
		t.Fatalf("handle after retry calls=%d closed=%v, want calls=2 closed=true", calls, handleClosed)
	}
	if manager.getExposure("retry-exposure") != nil {
		t.Fatal("successful retry left exposure listed")
	}
	waitForTunnelExposureState(t, events, "closed")
}

func TestTunnelExposureManagerCloseReportsAndRetriesHandleFailures(t *testing.T) {
	manager := newTunnelExposureManager()
	closeErr := errors.New("process tree still alive after forced shutdown")
	handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: closeErr}
	provider := &orderedTestProvider{
		id: "shutdown-retry",
		open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			return handle, nil
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	openTestTunnelExposure(t, manager, "shutdown-retry", "shutdown-exposure")

	if err := manager.close(); !errors.Is(err, closeErr) {
		t.Fatalf("manager close error = %v, want %v", err, closeErr)
	}
	if calls, handleClosed := handle.snapshot(); calls != 1 || handleClosed {
		t.Fatalf("handle after failed manager close calls=%d closed=%v, want calls=1 closed=false", calls, handleClosed)
	}
	if manager.getExposure("shutdown-exposure") == nil {
		t.Fatal("failed manager close lost the retryable exposure handle")
	}
	if err := manager.close(); err != nil {
		t.Fatalf("retry manager close error = %v, want nil", err)
	}
	if calls, handleClosed := handle.snapshot(); calls != 2 || !handleClosed {
		t.Fatalf("handle after retried manager close calls=%d closed=%v, want calls=2 closed=true", calls, handleClosed)
	}
	if manager.getExposure("shutdown-exposure") != nil {
		t.Fatal("successful retry manager close left exposure listed")
	}
}

func TestTunnelExposureOpenAbortReportsHandleCloseFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		started := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer unblock()
		closeErr := errors.New("could not release tunnel process")
		handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: closeErr}
		provider := &orderedTestProvider{
			id: "open-abort",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				close(started)
				<-release
				return handle, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		errCh := make(chan *hostError, 1)
		go func() {
			_, err := manager.open(context.Background(), struct {
				providerID string
				host       string
				port       int
				id         string
				label      string
				slug       string
			}{providerID: "open-abort", host: "127.0.0.1", port: 3000, id: "aborting-exposure"})
			errCh <- err
		}()
		<-started
		closeResult := make(chan tunnelCloseOutcome, 1)
		go func() {
			closed, err := manager.closeExposure(context.Background(), "aborting-exposure")
			closeResult <- tunnelCloseOutcome{closed: closed, err: err}
		}()
		synctest.Wait()
		var early *tunnelCloseOutcome
		select {
		case outcome := <-closeResult:
			early = &outcome
		default:
		}
		unblock()
		openErr := <-errCh
		outcome := tunnelCloseOutcome{}
		if early != nil {
			outcome = *early
			t.Errorf("closeExposure returned while provider.Open was pending: %+v", outcome)
		} else {
			outcome = <-closeResult
		}
		if openErr == nil || openErr.code != "aborted" {
			t.Errorf("aborted open error = %+v, want aborted", openErr)
		}
		if outcome.closed || !errors.Is(outcome.err, closeErr) {
			t.Errorf("close while opening = %+v, want false and %v", outcome, closeErr)
		}
		current := manager.getExposure("aborting-exposure")
		if current == nil || current["state"] != "error" {
			t.Errorf("exposure after failed cleanup = %+v, want retained retryable error", current)
		} else if message, _ := current["error"].(string); !strings.Contains(message, closeErr.Error()) {
			t.Errorf("exposure error = %q, want %q", message, closeErr.Error())
		}
		if calls, handleClosed := handle.snapshot(); calls != 1 || handleClosed {
			t.Errorf("aborted handle calls=%d closed=%v, want one failed close", calls, handleClosed)
		}
		closed, err := manager.closeExposure(context.Background(), "aborting-exposure")
		if !closed || err != nil {
			t.Errorf("retry close = (%v, %v), want success", closed, err)
		}
		if calls, handleClosed := handle.snapshot(); calls != 2 || !handleClosed {
			t.Errorf("retried handle calls=%d closed=%v, want calls=2 closed=true", calls, handleClosed)
		}
	})
}

type closeAndWaitTunnelHandle struct {
	mu                sync.Mutex
	closeCalls        int
	closeAndWaitCalls int
	entered           chan struct{}
	enteredOnce       sync.Once
	release           chan struct{}
}

func (h *closeAndWaitTunnelHandle) Close() error {
	h.mu.Lock()
	h.closeCalls++
	h.mu.Unlock()
	return nil
}

func (h *closeAndWaitTunnelHandle) CloseAndWait() error {
	h.mu.Lock()
	h.closeAndWaitCalls++
	h.mu.Unlock()
	if h.entered != nil {
		h.enteredOnce.Do(func() { close(h.entered) })
	}
	if h.release != nil {
		<-h.release
	}
	return nil
}

func (h *closeAndWaitTunnelHandle) snapshot() (closeCalls, closeAndWaitCalls int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closeCalls, h.closeAndWaitCalls
}

func TestTunnelExposureCloseCancellationWhileOpeningKeepsLateHandleOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		events := make(chan tunnelManagerEvent, 32)
		manager.subscribe(func(event tunnelManagerEvent) {
			if event.Kind == "exposure.changed" && event.Exposure != nil {
				events <- event
			}
		})
		openStarted := make(chan struct{})
		releaseOpen := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseOpen) }) }
		defer release()
		closeErr := errors.New("late canceled cleanup failed")
		handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: closeErr}
		provider := &orderedTestProvider{
			id: "late-open-cancel",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				close(openStarted)
				<-releaseOpen
				return handle, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		openResult := make(chan *hostError, 1)
		go func() {
			_, err := manager.open(context.Background(), struct {
				providerID string
				host       string
				port       int
				id         string
				label      string
				slug       string
			}{providerID: "late-open-cancel", host: "127.0.0.1", port: 3000, id: "late-cancel"})
			openResult <- err
		}()
		<-openStarted
		ctx, cancel := context.WithCancel(context.Background())
		closeResult := make(chan tunnelCloseOutcome, 1)
		go func() {
			closed, err := manager.closeExposure(ctx, "late-cancel")
			closeResult <- tunnelCloseOutcome{closed: closed, err: err}
		}()
		synctest.Wait()
		var early *tunnelCloseOutcome
		select {
		case outcome := <-closeResult:
			early = &outcome
		default:
		}
		cancel()
		var outcome tunnelCloseOutcome
		if early != nil {
			outcome = *early
			t.Errorf("closeExposure returned while provider.Open was still pending: %+v", outcome)
		} else {
			outcome = <-closeResult
		}
		if outcome.closed || !errors.Is(outcome.err, context.Canceled) {
			t.Errorf("canceled close = %+v, want context.Canceled without claiming closed", outcome)
		}
		release()
		openErr := <-openResult
		if openErr == nil || openErr.code != "aborted" {
			t.Errorf("late Open error = %+v, want aborted", openErr)
		}
		failedEvent := waitForTunnelExposureState(t, events, "error")
		if message, _ := failedEvent.Exposure["error"].(string); !strings.Contains(message, closeErr.Error()) {
			t.Errorf("late cleanup error event = %q, want %q", message, closeErr.Error())
		}
		current := manager.getExposure("late-cancel")
		if current == nil || current["state"] != "error" {
			t.Errorf("exposure after canceled wait and late cleanup failure = %+v, want retained error", current)
		}
		if calls, handleClosed := handle.snapshot(); calls != 1 || handleClosed {
			t.Errorf("late handle after failed cleanup calls=%d closed=%v, want calls=1 closed=false", calls, handleClosed)
		}
		closed, err := manager.closeExposure(context.Background(), "late-cancel")
		if !closed || err != nil {
			t.Errorf("retry close = (closed=%v, err=%v), want success", closed, err)
		}
		if calls, handleClosed := handle.snapshot(); calls != 2 || !handleClosed {
			t.Errorf("handle after retry calls=%d closed=%v, want calls=2 closed=true", calls, handleClosed)
		}
	})
}

func TestTunnelExposureShutdownSealsAndJoinsInFlightOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		openStarted := make(chan struct{})
		releaseOpen := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseOpen) }) }
		defer release()
		closeErr := errors.New("late shutdown cleanup failed")
		handle := &scriptedCloseTunnelHandle{failCalls: 1, failErr: closeErr}
		provider := &orderedTestProvider{
			id: "shutdown-open",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				close(openStarted)
				<-releaseOpen
				return handle, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		extraProvider := &orderedTestProvider{
			id: "shutdown-extra",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				return noopTunnelHandle{}, nil
			},
		}
		if err := manager.registerProvider(extraProvider); err != nil {
			t.Fatal(err)
		}
		openResult := make(chan *hostError, 1)
		go func() {
			_, err := manager.open(context.Background(), struct {
				providerID string
				host       string
				port       int
				id         string
				label      string
				slug       string
			}{providerID: "shutdown-open", host: "127.0.0.1", port: 3000, id: "shutdown-opening"})
			openResult <- err
		}()
		<-openStarted
		shutdownResult := make(chan error, 1)
		go func() { shutdownResult <- manager.close() }()
		synctest.Wait()
		var early *error
		select {
		case err := <-shutdownResult:
			early = &err
		default:
		}
		_, rejectedErr := manager.open(context.Background(), struct {
			providerID string
			host       string
			port       int
			id         string
			label      string
			slug       string
		}{providerID: "shutdown-extra", host: "127.0.0.1", port: 3000, id: "shutdown-new"})
		if rejectedErr == nil {
			t.Error("manager accepted a new exposure after shutdown sealed admission")
		}
		release()
		openErr := <-openResult
		var shutdownErr error
		if early != nil {
			shutdownErr = *early
			t.Errorf("manager shutdown returned while provider.Open was still pending: %v", shutdownErr)
		} else {
			shutdownErr = <-shutdownResult
		}
		if !errors.Is(shutdownErr, closeErr) {
			t.Errorf("shutdown error = %v, want late cleanup failure %v", shutdownErr, closeErr)
		}
		if openErr == nil || openErr.code != "aborted" {
			t.Errorf("late Open error = %+v, want aborted", openErr)
		}
		current := manager.getExposure("shutdown-opening")
		if current == nil || current["state"] != "error" {
			t.Errorf("exposure after failed shutdown cleanup = %+v, want retained retryable record", current)
		}
		if calls, handleClosed := handle.snapshot(); calls != 1 || handleClosed {
			t.Errorf("late handle after shutdown failure calls=%d closed=%v, want calls=1 closed=false", calls, handleClosed)
		}
		if err := manager.close(); err != nil {
			t.Errorf("retry manager close error = %v, want nil", err)
		}
		if calls, handleClosed := handle.snapshot(); calls != 2 || !handleClosed {
			t.Errorf("handle after retried shutdown calls=%d closed=%v, want calls=2 closed=true", calls, handleClosed)
		}
		if manager.getExposure("shutdown-opening") != nil {
			t.Error("successful retried shutdown left the exposure listed")
		}
	})
}

func TestTunnelExposureStaleCallbacksCannotMutateReusedExposureID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		var firstEvents, secondEvents tunnelExposureProviderEvents
		handleOne := &scriptedCloseTunnelHandle{}
		handleTwo := &scriptedCloseTunnelHandle{}
		opens := 0
		provider := &orderedTestProvider{
			id: "reuse",
			open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				opens++
				if opens == 1 {
					firstEvents = events
					return handleOne, nil
				}
				secondEvents = events
				return handleTwo, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		openTestTunnelExposure(t, manager, "reuse", "shared-id")
		firstEvents.OnEvent("ready", "https://first.example.test", "ephemeral", "", "")
		if closed, err := manager.closeExposure(context.Background(), "shared-id"); !closed || err != nil {
			t.Fatalf("first close = (closed=%v, err=%v), want success", closed, err)
		}
		openTestTunnelExposure(t, manager, "reuse", "shared-id")
		secondEvents.OnEvent("ready", "https://second.example.test", "ephemeral", "", "")
		firstEvents.OnEvent("error", "https://stale.example.test", "ephemeral", "stale detail", "stale error")
		firstEvents.OnClosed("stale process exit")
		firstEvents.OnCloseFailed("stale cleanup failure")
		current := manager.getExposure("shared-id")
		if current == nil || current["state"] != "ready" || current["url"] != "https://second.example.test" || current["error"] != nil {
			t.Fatalf("reused exposure after stale callbacks = %+v, want current generation ready untouched", current)
		}
		if closed, err := manager.closeExposure(context.Background(), "shared-id"); !closed || err != nil {
			t.Fatalf("second close = (closed=%v, err=%v), want success", closed, err)
		}
		if callsOne, closedOne := handleOne.snapshot(); callsOne != 1 || !closedOne {
			t.Errorf("first generation handle calls=%d closed=%v, want closed once", callsOne, closedOne)
		}
		if callsTwo, closedTwo := handleTwo.snapshot(); callsTwo != 1 || !closedTwo {
			t.Errorf("second generation handle calls=%d closed=%v, want closed once", callsTwo, closedTwo)
		}
	})
}

func TestTunnelExposureStaleLateOpenResultCannotTouchNewGeneration(t *testing.T) {
	tests := []struct {
		name      string
		openError error
	}{
		{name: "late handle"},
		{name: "late error", openError: errors.New("old generation failed to open")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				manager := newTunnelExposureManager()
				defer func() { _ = manager.close() }()
				openStarted := make(chan struct{})
				releaseOpen := make(chan struct{})
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(releaseOpen) }) }
				defer release()
				var oldEvents, newEvents tunnelExposureProviderEvents
				oldHandle := &scriptedCloseTunnelHandle{}
				newHandle := &scriptedCloseTunnelHandle{}
				opens := 0
				provider := &orderedTestProvider{
					id: "stale-open",
					open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
						opens++
						if opens == 1 {
							oldEvents = events
							close(openStarted)
							<-releaseOpen
							if tc.openError != nil {
								return nil, tc.openError
							}
							return oldHandle, nil
						}
						newEvents = events
						return newHandle, nil
					},
				}
				if err := manager.registerProvider(provider); err != nil {
					t.Fatal(err)
				}
				oldResult := make(chan *hostError, 1)
				go func() {
					_, err := manager.open(context.Background(), struct {
						providerID string
						host       string
						port       int
						id         string
						label      string
						slug       string
					}{providerID: "stale-open", host: "127.0.0.1", port: 3000, id: "shared-id"})
					oldResult <- err
				}()
				<-openStarted
				oldEvents.OnClosed("old generation closed before Open returned")
				openTestTunnelExposure(t, manager, "stale-open", "shared-id")
				newEvents.OnEvent("ready", "https://new-generation.example.test", "ephemeral", "", "")
				release()
				oldErr := <-oldResult
				if oldErr == nil || oldErr.code != "aborted" && oldErr.code != "open_failed" {
					t.Errorf("old generation Open error = %+v, want aborted/open_failed", oldErr)
				}
				current := manager.getExposure("shared-id")
				if current == nil || current["state"] != "ready" || current["url"] != "https://new-generation.example.test" {
					t.Errorf("new generation after stale Open result = %+v, want ready and untouched", current)
				}
				if callsOld, closedOld := oldHandle.snapshot(); tc.openError == nil && (callsOld != 1 || !closedOld) {
					t.Errorf("old generation late handle calls=%d closed=%v, want closed once", callsOld, closedOld)
				}
				if callsNew, closedNew := newHandle.snapshot(); callsNew != 0 || closedNew {
					t.Errorf("new generation handle touched by stale Open: calls=%d closed=%v", callsNew, closedNew)
				}
				if closed, err := manager.closeExposure(context.Background(), "shared-id"); !closed || err != nil {
					t.Errorf("close new generation = (closed=%v, err=%v), want success", closed, err)
				}
				if callsNew, closedNew := newHandle.snapshot(); callsNew != 1 || !closedNew {
					t.Errorf("new generation handle after close calls=%d closed=%v, want closed once", callsNew, closedNew)
				}
			})
		})
	}
}

func TestTunnelExposureManagerShutdownUsesCloseAndWaitBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := newTunnelExposureManager()
		defer func() { _ = manager.close() }()
		var (
			channelHandle *closeAndWaitTunnelHandle
			releaseOnce   sync.Once
			release       func()
		)
		channelHandle = &closeAndWaitTunnelHandle{
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		release = func() { releaseOnce.Do(func() { close(channelHandle.release) }) }
		defer release()
		provider := &orderedTestProvider{
			id: "barrier",
			open: func(_ context.Context, _ string, _ map[string]any, _ tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
				return channelHandle, nil
			},
		}
		if err := manager.registerProvider(provider); err != nil {
			t.Fatal(err)
		}
		openTestTunnelExposure(t, manager, "barrier", "barrier-exposure")
		closeDone := make(chan error, 1)
		go func() { closeDone <- manager.close() }()
		select {
		case <-channelHandle.entered:
		case err := <-closeDone:
			t.Fatalf("manager shutdown returned without CloseAndWait barrier: %v", err)
		case <-time.After(time.Second):
			t.Fatal("manager shutdown did not call CloseAndWait")
		}
		synctest.Wait()
		select {
		case err := <-closeDone:
			t.Fatalf("manager shutdown returned while CloseAndWait was still draining: %v", err)
		default:
		}
		release()
		if err := <-closeDone; err != nil {
			t.Fatalf("manager shutdown error = %v, want nil", err)
		}
		closeCalls, closeAndWaitCalls := channelHandle.snapshot()
		if closeCalls != 0 || closeAndWaitCalls != 1 {
			t.Fatalf("handle close=%d closeAndWait=%d, want 0 and 1", closeCalls, closeAndWaitCalls)
		}
	})
}
