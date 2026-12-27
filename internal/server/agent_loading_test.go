package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Two requests arriving while an agent is cold must share one provider process. Without the
// in-flight registry both see "not loaded" and each spawns one; the loser's process is orphaned
// and keeps the session file open.
func TestEnsureAgentLoadedDeduplicatesConcurrentLoads(t *testing.T) {
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "project")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	rec := store.AgentRecord{
		ID: "agt_conc", Cwd: workDir, Provider: "pi",
		LastStatus: "idle",
		CreatedAt:  "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	got := make([]*managedAgent, 8)
	for i := range got {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			mp, loadErr := srv.ensureAgentLoaded("agt_conc")
			if loadErr == nil {
				got[idx] = mp
			}
		}(i)
	}
	wg.Wait()

	first := got[0]
	if first == nil {
		t.Fatal("no caller got an agent")
	}
	for _, mp := range got[1:] {
		if mp != nil && mp != first {
			t.Fatal("concurrent loads produced more than one session")
		}
	}
	srv.mu.Lock()
	count := len(srv.agents)
	srv.mu.Unlock()
	if count != 1 {
		t.Fatalf("agents map holds %d sessions, want 1", count)
	}
}

func holdArchiveColdLoad(t *testing.T, srv *Server, id string, peer providers.ManagedSession) (chan<- struct{}, <-chan error) {
	t.Helper()
	preparing := make(chan struct{})
	release := make(chan struct{})
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		close(preparing)
		<-release
		return peer, nil
	}
	loaded := make(chan error, 1)
	go func() {
		_, err := srv.ensureAgentLoaded(id)
		loaded <- err
	}()
	select {
	case <-preparing:
	case err := <-loaded:
		t.Fatalf("load did not reach provider: %v", err)
	}
	return release, loaded
}

func TestWorkspaceArchiveCancellationWhileWaitingForColdLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newStubFactoryTestServer(t, "pi", "")
		_, ws, err := srv.ensureWorkspaceForCwd(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "cold-workspace", Cwd: ws.Cwd, WorkspaceID: ws.WorkspaceID, Provider: "pi"})
		peer := newRecordingNativeSession()
		release, loaded := holdArchiveColdLoad(t, srv, rec.ID, peer)
		ctx, disconnect := context.WithCancel(t.Context())
		run := srv.reserveWorkspaceOperation(ctx, archiveOperation, []string{ws.WorkspaceID}, false, "", "first")
		archived := make(chan workspaceOperationResult, 1)
		go func() { archived <- run() }()
		synctest.Wait()
		disconnect()
		synctest.Wait()
		if len(archived) != 1 {
			t.Error("canceled archive is still waiting for the unrelated provider launch")
		}
		close(release)
		if err := <-loaded; err != nil {
			t.Fatalf("admitted load failed: %v", err)
		}
		if result := <-archived; !result.canceled || result.archivedAt != nil || result.err != nil {
			t.Errorf("archive continued after pre-native cancellation: %+v", result)
		}
		if current, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || current.ArchivedAt != nil {
			t.Errorf("workspace did not stay active: %+v", current)
		}
		if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt != nil || peer.closes() != 0 {
			t.Errorf("archive retired an admitted launch: %+v %v closes=%d", saved, err, peer.closes())
		}
		nativeCalls(t, peer, nil)
	})
}

func TestArchiveWaitsForColdLoadBeforeChoosingNativeOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newStubFactoryTestServer(t, "pi", "")
		rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "cold", Cwd: t.TempDir(), Provider: "pi"})
		peer := newRecordingNativeSession()
		release, loaded := holdArchiveColdLoad(t, srv, rec.ID, peer)
		archived := make(chan error, 1)
		go func() { archived <- srv.archiveAgentByID(t.Context(), rec.ID, "archive") }()
		synctest.Wait()
		if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt != nil {
			t.Errorf("archive committed during provider preparation: %+v %v", saved, err)
		}
		close(release)
		if err := <-loaded; err != nil {
			t.Errorf("original load did not finish: %v", err)
		}
		if err := <-archived; err != nil {
			t.Fatal(err)
		}
		nativeCalls(t, peer, []bool{true})
		if peer.closes() != 1 {
			t.Fatalf("closed the newly loaded provider %d times, want once", peer.closes())
		}
		if _, err := srv.ensureAgentLoaded(rec.ID); err == nil {
			t.Fatal("archived session became runnable")
		}
	})
}

type firstHandleArchiveSession struct {
	*recordingNativeSession
	file               string
	finishRegistration chan struct{}
}

func (s *firstHandleArchiveSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{SessionID: "first", SessionFile: s.file}, nil
}

func (s *firstHandleArchiveSession) OnEvent(fn func(map[string]any)) func() {
	<-s.finishRegistration
	return s.recordingNativeSession.OnEvent(fn)
}

func TestArchiveAcceptsFirstHandleFromAdmittedColdLoad(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newStubFactoryTestServer(t, "pi", "")
		rec := coldAgent(t, srv, "pending-handle", "pi")
		peer := &firstHandleArchiveSession{newRecordingNativeSession(), filepath.Join(rec.Cwd, "first.jsonl"), make(chan struct{})}
		launch, loaded := holdArchiveColdLoad(t, srv, rec.ID, peer)
		// Archive has planned an agent without a handle and is waiting for
		// the admitted load. Let the initial GetState finish before OnEvent.
		archived := make(chan error, 1)
		go func() { archived <- srv.archiveAgentByID(t.Context(), rec.ID, "archive") }()
		synctest.Wait()
		close(launch)
		synctest.Wait()
		if active, err := srv.store.GetAgent(rec.ID); err != nil || active == nil || active.ArchivedAt != nil || nativeSessionHandle(*active) != peer.file {
			t.Errorf("first handle was not committed during registration: %+v %v", active, err)
		}
		close(peer.finishRegistration)
		if err := <-loaded; err != nil {
			t.Fatal(err)
		}
		if err := <-archived; err != nil {
			t.Errorf("archive rejected its admitted session's first handle: %v", err)
		}
		saved, err := srv.store.GetAgent(rec.ID)
		if err != nil || saved == nil || saved.ArchivedAt == nil || nativeSessionHandle(*saved) != peer.file || peer.closes() != 1 {
			t.Errorf("archive lost the loaded session: %+v %v closes=%d", saved, err, peer.closes())
		}
		nativeCalls(t, peer.recordingNativeSession, []bool{true})
	})
}

func TestArchiveWithEmptyHandleCannotClaimAlreadyBoundReplacement(t *testing.T) {
	srv := newStubFactoryTestServer(t, "pi", "")
	rec := coldAgent(t, srv, "other-handle", "pi")
	plan, err := srv.store.PlanAgentArchive(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "other", NativeHandle: "other"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	peer := newRecordingNativeSession()
	attachRecordingSession(t, srv, rec, peer)
	if _, err := srv.commitArchive(t.Context(), plan, "2026-01-01T00:00:00Z"); !errors.Is(err, store.ErrArchiveChanged) {
		t.Fatalf("archive took another session's handle: %v", err)
	}
	nativeCalls(t, peer, nil)
	if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt != nil || nativeSessionHandle(*saved) != "other" || peer.closes() != 0 {
		t.Fatalf("replacement was retired: %+v %v closes=%d", saved, err, peer.closes())
	}
}

// An archived agent is history. Resuming it would resurrect a conversation the user removed
// and start spending tokens on it again.
func TestEnsureAgentLoadedRejectsArchived(t *testing.T) {
	workDir := t.TempDir()
	srv := newStubFactoryTestServer(t, "pi", "")

	archived := "2026-01-01T00:00:00Z"
	rec := store.AgentRecord{
		ID: "agt_arch", Cwd: workDir, Provider: "pi",
		LastStatus: "idle", ArchivedAt: &archived,
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if _, loadErr := srv.ensureAgentLoaded("agt_arch"); loadErr == nil || !strings.Contains(loadErr.Error(), "archived") {
		t.Fatalf("expected rejection for archived agent, got %v", loadErr)
	}
	srv.mu.Lock()
	count := len(srv.agents)
	srv.mu.Unlock()
	if count != 0 {
		t.Fatalf("an archived agent must not spawn a provider, got %d sessions", count)
	}
}

// A record naming a provider this build does not register must fail with that reason rather
// than an opaque exec error.
func TestEnsureAgentLoadedRejectsUnknownProvider(t *testing.T) {
	workDir := t.TempDir()
	srv := newStubFactoryTestServer(t, "pi", "")

	rec := store.AgentRecord{
		ID: "agt_unknown", Cwd: workDir, Provider: "not-a-provider",
		LastStatus: "idle",
		CreatedAt:  "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	_, loadErr := srv.ensureAgentLoaded("agt_unknown")
	if loadErr == nil {
		t.Fatal("expected an error for an unknown provider")
	}
	if !strings.Contains(loadErr.Error(), "unavailable provider") {
		t.Fatalf("error should name the provider problem: %v", loadErr)
	}
}
