package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Adoption must not transfer ownership, even when another pool owns the peer.
func TestAcquireExisting(t *testing.T) {
	owner, ctx := nativeOpenCodeFixture(t, 1)
	server, err := owner.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	adopter, _ := nativeOpenCodeFixture(t, 1)
	adopted := adopter.AcquireExisting(server.URL)
	if adopted == nil || adopted.URL != server.URL || adopted.process != nil {
		t.Fatal("adoption changed service ownership")
	}
	adopter.Shutdown()
	if !probeOpenCodeServer(server) {
		t.Fatal("adopting pool stopped another owner's peer")
	}
	if adopter.AcquireExisting("") != nil {
		t.Fatal("an empty endpoint was adopted")
	}
	owner.Shutdown()
	if adopter.AcquireExisting(server.URL) != nil {
		t.Fatal("a stopped controlled peer was adopted")
	}
}

func TestAcquireDoesNotRetireLeasedServerOnProbeFailure(t *testing.T) {
	pool := NewOpenCodePool(t.TempDir(), "opencode", nil)
	live := &OpenCodeServer{leases: 1, URL: "http://127.0.0.1:1"}
	pool.current = live
	pool.probe = func(*OpenCodeServer) bool { return false }
	pool.allocPort = func() (int, error) { return 0, errors.New("unexpected restart") }
	if _, err := pool.Acquire(t.Context()); err == nil || live.retired || pool.current != live || live.leases != 1 {
		t.Fatalf("failed probe disrupted lease: %v, retired=%v", err, live.retired)
	}
	pool.probe = func(*OpenCodeServer) bool { return true }
	if server, err := pool.Acquire(t.Context()); err != nil || server != live || live.leases != 2 {
		t.Fatalf("did not reuse live server: %v", err)
	}
}

func TestAcquireDeduplicatesConcurrentStarts(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 1)
	type result struct {
		server *OpenCodeServer
		err    error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() { server, err := pool.Acquire(ctx); results <- result{server, err} }()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.server != second.server {
		t.Fatal("concurrent v1 clients did not share one owned process")
	}
}

func TestStartFailsWhenServerDoesNotAnswer(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 1)
	started := filepath.Join(t.TempDir(), "started")
	pool.env["BYSPACE_TEST_NATIVE_STARTED"] = started
	pool.env["BYSPACE_TEST_NATIVE_SIGNAL"] = "stall"
	startCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := pool.Acquire(startCtx); result <- err }()
	waitNativeFile(t, ctx, started)
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("an unready v1 process was published")
	}
}

func TestStartProcessErrorIsReported(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 1)
	pool.env["BYSPACE_TEST_NATIVE_RESPONSE"] = "exit"
	if server, err := pool.Acquire(ctx); err == nil || server != nil {
		t.Fatal("a failed controlled launch was accepted")
	}
}

func TestStartBuildsServeCommand(t *testing.T) {
	// The native fixture rejects any argv other than the complete helper prefix
	// followed by the legacy `serve --port N` contract.
	pool, ctx := nativeOpenCodeFixture(t, 1)
	server, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if server.Version != 1 || server.Port <= 0 || server.URL != fmt.Sprintf("http://127.0.0.1:%d", server.Port) {
		t.Fatal("legacy wrapper startup contract changed")
	}
	if _, err := os.Stat(pool.homeDir); err != nil {
		t.Fatal("owned process did not use its isolated home")
	}
}
