package server

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// newShutdownTestServer builds an isolated server and returns an idempotent Close wrapper so a test can
// assert on the Close barrier and still let cleanup run safely.
func newShutdownTestServer(t *testing.T) (*Server, func() error) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: filepath.Join(t.TempDir(), "home"),
		Version: "test", SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	closeFn := sync.OnceValue(srv.Close)
	t.Cleanup(func() { _ = closeFn() })
	return srv, closeFn
}

func newCleanTestServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	deviceDir := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(deviceDir, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func (r *recordingSink) binaryCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.binaries
}

func TestEffectiveThinkingOptionPrefersRuntime(t *testing.T) {
	runtimeLevel := "high"
	configured := "max"
	got := effectiveThinkingOptionID(store.AgentRecord{
		RuntimeInfo: &store.AgentRuntimeInfo{Provider: "pi", ThinkingOptionID: &runtimeLevel},
	}, configured)
	if got != "high" {
		t.Fatalf("effective = %v, want high", got)
	}
	got = effectiveThinkingOptionID(store.AgentRecord{RuntimeInfo: &store.AgentRuntimeInfo{Provider: "pi"}}, configured)
	if got != "max" {
		t.Fatalf("effective = %v, want max", got)
	}
	got = effectiveThinkingOptionID(store.AgentRecord{}, configured)
	if got != "max" {
		t.Fatalf("effective = %v, want max", got)
	}
	empty := "   "
	got = effectiveThinkingOptionID(store.AgentRecord{
		RuntimeInfo: &store.AgentRuntimeInfo{Provider: "pi", ThinkingOptionID: &empty},
	}, configured)
	if got != nil {
		t.Fatalf("effective = %v, want nil", got)
	}
}

func TestEnsureUnarchivedAgentLoadedRejectsArchived(t *testing.T) {
	srv := newCleanTestServer(t)
	archived := "2026-01-01T00:00:00Z"
	record := store.AgentRecord{
		ID: "agt_archived", Provider: "pi", Cwd: t.TempDir(), ArchivedAt: &archived, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(record); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.ensureUnarchivedAgentLoaded("agt_archived"); err == nil {
		t.Fatal("an archived agent must not load")
	} else if !strings.Contains(err.Error(), "archived") {
		t.Fatalf("err = %v", err)
	}
}

func TestWaitForRunStartTimesOut(t *testing.T) {
	srv := newCleanTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := srv.waitForRunStart(ctx, "agt_missing", "pi"); err == nil {
		t.Fatal("an agent that never starts must time out")
	}
}

func TestWaitForRunStartAcceptsIdle(t *testing.T) {
	srv := newCleanTestServer(t)
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_idle", Provider: "pi", Cwd: "/tmp", LastStatus: "idle",
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.waitForRunStart(context.Background(), "agt_idle", "pi"); err != nil {
		t.Fatalf("an idle agent completed its turn, that is not a timeout: %v", err)
	}
}
