package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// newAgentCreateTestServer builds a server for the create path alone. It leaves out the shell
// script that stands in for Pi, which these tests never launch, so they run on every platform.
func newAgentCreateTestServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, err := New(Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestCreateAgentSubmitsImageOnlyInitialPrompt(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	sink := &recordingSink{}
	raw := []byte(`{
		"requestId": "image-only-initial-prompt",
		"initialPrompt": "",
		"images": [{"data": "aGVsbG8=", "mimeType": "image/png"}],
		"config": {
			"provider": "mock",
			"cwd": "` + strings.ReplaceAll(t.TempDir(), `\`, `\\`) + `",
			"featureValues": {"mockPromptRejections": 1}
		}
	}`)

	srv.handleCreateAgent(t.Context(), sink, raw)

	failure := lastSessionPayload[struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}](t, sink, "status")
	if failure.Status != "agent_create_failed" || failure.Error != "Requested mock prompt rejection" {
		t.Fatalf("image-only prompt did not reach the provider: %+v", failure)
	}
}

func TestCreateAgentFailsWhenInitialPromptIsRejected(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	sink := &recordingSink{}
	raw := []byte(`{
		"requestId": "reject-initial-prompt",
		"initialPrompt": "start work",
		"config": {
			"provider": "mock",
			"cwd": "` + strings.ReplaceAll(t.TempDir(), `\`, `\\`) + `",
			"featureValues": {"mockPromptRejections": 1}
		}
	}`)

	srv.handleCreateAgent(t.Context(), sink, raw)

	failure := lastSessionPayload[struct {
		Status    string `json:"status"`
		RequestID string `json:"requestId"`
		Error     string `json:"error"`
	}](t, sink, "status")
	if failure.Status != "agent_create_failed" || failure.RequestID != "reject-initial-prompt" {
		t.Fatalf("unexpected creation response: %+v", failure)
	}
	if failure.Error != "Requested mock prompt rejection" {
		t.Fatalf("creation error = %q", failure.Error)
	}

	sink.mu.Lock()
	frames := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	for _, frame := range frames {
		if strings.Contains(frame, `"status":"agent_created"`) {
			t.Fatalf("rejected creation also reported success: %s", frame)
		}
	}

	srv.mu.Lock()
	agentCount := len(srv.agents)
	srv.mu.Unlock()
	if agentCount != 0 {
		t.Fatalf("in-memory agents = %d, want 0", agentCount)
	}
	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 0 {
		t.Fatalf("persisted agents = %+v, want none", agents)
	}
}

type gatedStateSession struct {
	providers.ManagedSession
	entered chan struct{}
	release chan struct{}
}

func (s *gatedStateSession) GetState(ctx context.Context) (*sdk.SessionState, error) {
	close(s.entered)
	select {
	case <-s.release:
		return s.ManagedSession.GetState(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestDiscardedAgentCannotBeRecreatedByPersistenceSync(t *testing.T) {
	srv := newTunnelTestServer(t, false)
	cwd := t.TempDir()
	session := &gatedStateSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd, Model: "e2e-fast-stream"}),
		entered:        make(chan struct{}),
		release:        make(chan struct{}),
	}
	mp := &managedPi{
		record:  store.AgentRecord{ID: "discarded-during-sync", Provider: "mock", Cwd: cwd},
		session: session,
	}
	srv.agents[mp.recordSnapshot().ID] = mp
	if err := srv.store.UpsertAgent(mp.recordSnapshot()); err != nil {
		t.Fatal(err)
	}

	syncDone := make(chan error, 1)
	go func() { syncDone <- srv.syncPiPersistenceChecked(mp) }()
	<-session.entered
	srv.discardCreatedAgent(mp, mp.recordSnapshot().ID)
	close(session.release)
	if err := <-syncDone; err != nil {
		t.Fatal(err)
	}

	persisted, err := srv.store.GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted != nil {
		t.Fatalf("persistence sync recreated discarded agent: %+v", persisted)
	}
}
