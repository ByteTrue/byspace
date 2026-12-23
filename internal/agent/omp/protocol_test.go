package omp

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/jsonl"
)

type fakeTransport struct {
	mu                 sync.Mutex
	callback           func(map[string]any)
	registered         chan struct{}
	request            map[string]any
	response           map[string]any
	err                error
	done               chan struct{}
	requestHasDeadline bool
}

func (f *fakeTransport) OnEvent(callback func(map[string]any)) func() {
	f.mu.Lock()
	f.callback = callback
	close(f.registered)
	f.mu.Unlock()
	return func() { f.mu.Lock(); f.callback = nil; f.mu.Unlock() }
}
func (f *fakeTransport) emit(message map[string]any) {
	f.mu.Lock()
	callback := f.callback
	f.mu.Unlock()
	if callback != nil {
		callback(message)
	}
}
func (f *fakeTransport) Request(ctx context.Context, request map[string]any) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.request = request
	_, f.requestHasDeadline = ctx.Deadline()
	return f.response, f.err
}
func (f *fakeTransport) getRequest() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.request
}
func (f *fakeTransport) Done() <-chan struct{} { return f.done }
func (*fakeTransport) Err() error              { return nil }
func ready(t *testing.T, transport *fakeTransport, message map[string]any) {
	t.Helper()
	select {
	case <-transport.registered:
	case <-time.After(time.Second):
		t.Fatal("transport did not register its event callback")
	}
	transport.emit(message)
}
func v2Ready() map[string]any {
	return map[string]any{"type": "ready", "protocolVersion": float64(1), "supportedProtocolVersions": []any{float64(1), float64(2)}, "maxFrameBytes": float64(jsonl.V2FrameBytes), "maxReassembledFrameBytes": float64(jsonl.V2ReassembledBytes)}
}

func TestEstablishProtocolNegotiatesV2AfterReady(t *testing.T) {
	transport := &fakeTransport{registered: make(chan struct{}), response: map[string]any{"protocolVersion": float64(2)}, done: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- EstablishProtocol(t.Context(), transport, time.Second) }()
	ready(t, transport, v2Ready())
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	request := transport.getRequest()
	if request["type"] != "negotiate_protocol" || request["protocolVersion"] != 2 {
		t.Fatalf("negotiation request=%#v", request)
	}
}
func TestEstablishProtocolKeepsV1WithoutNegotiation(t *testing.T) {
	transport := &fakeTransport{registered: make(chan struct{}), done: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- EstablishProtocol(t.Context(), transport, time.Second) }()
	ready(t, transport, map[string]any{"type": "ready", "protocolVersion": float64(1), "supportedProtocolVersions": []any{float64(1)}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if request := transport.getRequest(); request != nil {
		t.Fatalf("legacy OMP unexpectedly negotiated: %#v", request)
	}
}
func TestEstablishProtocolRequiresFrameCapabilitiesForV2(t *testing.T) {
	transport := &fakeTransport{registered: make(chan struct{}), done: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- EstablishProtocol(t.Context(), transport, time.Second) }()
	ready(t, transport, map[string]any{"type": "ready", "supportedProtocolVersions": []any{float64(1), float64(2)}, "protocolVersion": float64(1)})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if request := transport.getRequest(); request != nil {
		t.Fatalf("incomplete capability advertisement negotiated: %#v", request)
	}
}
func TestBuildLaunchArgsUsesOnlyNativeOMPFlags(t *testing.T) {
	got := BuildLaunchArgs([]string{"omp"}, "session-1", false, "provider/model", "high", []string{"--verbose"})
	want := []string{"omp", "--mode", "rpc-ui", "--verbose", "--model", "provider/model", "--thinking", "high", "--session", "session-1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv=%#v, want %#v", got, want)
	}
	got = BuildLaunchArgs([]string{"omp", "--mode=rpc-ui"}, "ignored", true, "", "", nil)
	want = []string{"omp", "--mode=rpc-ui", "--no-session"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv=%#v, want %#v", got, want)
	}
}
func TestBuildLaunchArgsPreservesExplicitCustomMode(t *testing.T) {
	for _, mode := range [][]string{{"--mode", "rpc"}, {"--mode=rpc"}} {
		command := append([]string{"omp"}, mode...)
		got := BuildLaunchArgs(command, "", true, "", "", nil)
		want := append(append([]string(nil), command...), "--no-session")
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("argv=%#v, want explicit custom mode %#v", got, want)
		}
	}
}

func TestEstablishProtocolReturnsNegotiationError(t *testing.T) {
	transport := &fakeTransport{registered: make(chan struct{}), response: map[string]any{}, err: errors.New("rejected"), done: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- EstablishProtocol(t.Context(), transport, time.Second) }()
	ready(t, transport, v2Ready())
	if err := <-done; err == nil || err.Error() != "OMP protocol v2 negotiation: rejected" {
		t.Fatalf("error=%v", err)
	}
}
func TestEstablishProtocolBoundsNegotiationRequest(t *testing.T) {
	transport := &fakeTransport{registered: make(chan struct{}), response: map[string]any{"protocolVersion": float64(2)}, done: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- EstablishProtocol(t.Context(), transport, time.Second) }()
	ready(t, transport, v2Ready())
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	transport.mu.Lock()
	bounded := transport.requestHasDeadline
	transport.mu.Unlock()
	if !bounded {
		t.Fatal("v2 negotiation request has no deadline")
	}
}

func TestEstablishProtocolTimesOutWithoutReady(t *testing.T) {
	transport := &fakeTransport{registered: make(chan struct{}), done: make(chan struct{})}
	err := EstablishProtocol(t.Context(), transport, time.Millisecond)
	if err == nil || err.Error() != "timed out waiting for OMP to become ready" {
		t.Fatalf("error=%v", err)
	}
}

var _ Transport = (*fakeTransport)(nil)

// Keep this import referenced by compile-time checks when protocol capability constants change.
var _ = jsonl.V2FrameBytes
var _ = jsonl.V2ReassembledBytes
