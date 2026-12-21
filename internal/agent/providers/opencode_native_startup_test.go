package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/opencodefixture"
)

// A native contract peer, never an installed provider. It rejects the other version's
// argv and answers only that version's authenticated readiness endpoint.
func TestOpenCodeNativeStartupFixture(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_NATIVE_OPENCODE") != "1" {
		return
	}
	opencodefixture.Main()
	os.Exit(0)
}

func verifiedOpenCodeFixtureCommand(t *testing.T, args []string) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("fixture executable is not an absolute regular file")
	}
	for _, arg := range append([]string{executable}, args...) {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank fixture argument")
		}
	}
	return executable
}

func nativeOpenCodeFixture(t *testing.T, version int) (*OpenCodePool, context.Context) {
	t.Helper()
	args := []string{"-test.run=^TestOpenCodeNativeStartupFixture$", "--"}
	executable := verifiedOpenCodeFixtureCommand(t, args)
	pool := NewOpenCodePool(t.TempDir(), executable, args)
	pool.SetEnv(map[string]string{"BYSPACE_TEST_NATIVE_OPENCODE": "1", "BYSPACE_TEST_NATIVE_VERSION": strconv.Itoa(version), "OPENCODE_PASSWORD": "configured-secret", "OPENCODE_SERVER_PASSWORD": "configured-secret"})
	t.Cleanup(pool.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return pool, ctx
}

func waitNativeFile(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("controlled native fixture did not acknowledge " + filepath.Base(path))
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestOpenCodeNativeRejectsReadiness(t *testing.T) {
	for _, response := range []string{"401", "404", "invalid", "wrong-version", "redirect"} {
		t.Run(response, func(t *testing.T) {
			pool, ctx := nativeOpenCodeFixture(t, 2)
			dir := t.TempDir()
			pool.env["BYSPACE_TEST_NATIVE_TREE"] = dir
			pool.env["BYSPACE_TEST_NATIVE_RESPONSE"] = response
			startCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			result := make(chan error, 1)
			go func() { _, err := pool.Acquire(startCtx); result <- err }()
			waitNativeFile(t, ctx, filepath.Join(dir, "request-api-info"))
			cancel()
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatalf("unvalidated readiness was accepted: %v", err)
			}
		})
	}
}

func TestOpenCodeNativeRejectsStartupSignals(t *testing.T) {
	for _, signal := range []string{"stderr", "wrong-host", "partial"} {
		t.Run(signal, func(t *testing.T) {
			pool, ctx := nativeOpenCodeFixture(t, 2)
			dir := t.TempDir()
			started := filepath.Join(dir, "started")
			pool.env["BYSPACE_TEST_NATIVE_TREE"] = dir
			pool.env["BYSPACE_TEST_NATIVE_STARTED"] = started
			pool.env["BYSPACE_TEST_NATIVE_SIGNAL"] = signal
			startCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			result := make(chan error, 1)
			go func() { _, err := pool.Acquire(startCtx); result <- err }()
			waitNativeFile(t, ctx, started)
			cancel()
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatalf("invalid startup signal was accepted: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "request-api-info")); !os.IsNotExist(err) {
				t.Fatal("startup contacted HTTP without a validated signal")
			}
		})
	}
}

func TestOpenCodeNativeConcurrentAcquisition(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 2)
	dir := t.TempDir()
	started, gate := filepath.Join(dir, "started"), filepath.Join(dir, "ready")
	pool.env["BYSPACE_TEST_NATIVE_STARTED"] = started
	pool.env["BYSPACE_TEST_NATIVE_READY_GATE"] = gate
	type acquired struct {
		server *OpenCodeServer
		err    error
	}
	results := make(chan acquired, 6)
	acquire := func() { server, err := pool.Acquire(ctx); results <- acquired{server, err} }
	go acquire()
	waitNativeFile(t, ctx, started)
	for i := 0; i < 5; i++ {
		go acquire()
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := pool.Acquire(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled waiter was accepted")
	}
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := <-results
	if first.err != nil {
		t.Fatal(first.err)
	}
	for i := 0; i < 5; i++ {
		next := <-results
		if next.err != nil || next.server != first.server {
			t.Fatal("concurrent clients did not share a ready owned generation")
		}
	}
}

func TestOpenCodeNativeShutdownCancelsStartup(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 2)
	started := filepath.Join(t.TempDir(), "started")
	pool.env["BYSPACE_TEST_NATIVE_STARTED"] = started
	pool.env["BYSPACE_TEST_NATIVE_SIGNAL"] = "stall"
	result := make(chan error, 1)
	go func() { _, err := pool.Acquire(context.Background()); result <- err }()
	waitNativeFile(t, ctx, started)
	closed := make(chan struct{})
	go func() { pool.Shutdown(); close(closed) }()
	select {
	case <-closed:
	case <-ctx.Done():
		t.Error("Shutdown waited for the startup budget instead of cancelling its owned start")
	}
	if err := <-result; err == nil {
		t.Fatal("stalled generation was published")
	}
}

func TestOpenCodeNativeV1WrapperStartup(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 1)
	server, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if server.Version != 1 || server.Port <= 0 {
		t.Fatal("legacy wrapper did not acquire its session endpoint")
	}
	pool.Shutdown()
	select {
	case <-server.done:
	case <-ctx.Done():
		t.Fatal("legacy wrapper root was not reaped")
	}
}

func TestOpenCodeNativeCanceledAcquire(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 2)
	if _, err := pool.Acquire(ctx); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := pool.Acquire(canceled); err != context.Canceled {
		t.Fatal("canceled acquisition returned a live server")
	}
}

func TestOpenCodeNativePrivateGenerations(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 2)
	first, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, otherCtx := nativeOpenCodeFixture(t, 2)
	second, err := other.Acquire(otherCtx)
	if err != nil {
		t.Fatal(err)
	}
	if first.password == second.password {
		t.Fatal("owned generations reused authorization")
	}
	for _, server := range []*OpenCodeServer{first, second} {
		encoded, err := json.Marshal(server)
		if err != nil {
			t.Fatal(err)
		}
		for _, output := range []string{fmt.Sprintf("%+v", server), fmt.Sprintf("%#v", server), string(encoded)} {
			if strings.Contains(output, server.password) {
				t.Fatal("owned authorization was disclosed")
			}
		}
	}
}

func TestOpenCodeNativeV2Startup(t *testing.T) {
	t.Setenv("OPENCODE_PASSWORD", "host-secret")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "host-secret")
	pool, ctx := nativeOpenCodeFixture(t, 2)
	server, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if server.Version != 2 || server.Port <= 0 || !strings.HasPrefix(server.URL, "http://127.0.0.1:") {
		t.Fatal("native v2 did not acquire a loopback endpoint")
	}
	second, err := pool.Acquire(ctx)
	if err != nil || second != server {
		t.Fatal("live native generation was not shared")
	}
	pool.Shutdown()
	select {
	case <-server.done:
	case <-ctx.Done():
		t.Fatal("owned root was not reaped")
	}
}
