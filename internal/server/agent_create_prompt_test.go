package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	return newAgentCreateTestServerAt(t, filepath.Join(t.TempDir(), "home"))
}

// Callers with a deliberate provider fixture seed its config before construction.
func newAgentCreateTestServerAt(t *testing.T, home string) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true}))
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
	}](t, sink, "agent.create.response")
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
	}](t, sink, "agent.create.response")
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

func TestRejectedLaunchReleasesObservationBeforeRemoval(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	launch, err := srv.createAgentWorktree(t.Context(), repo, nil, "release-before-remove")
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the observer's release barrier without relying on when the OS notices deletion.
	observer := newCheckoutObserver(srv)
	previous := srv.checkoutObserver
	srv.checkoutObserver = observer
	defer func() { srv.checkoutObserver = previous }()
	done := make(chan error, 1)
	go func() { done <- srv.rollbackAgentWorktree(t.Context(), launch) }()
	select {
	case req := <-observer.releases:
		_, statErr := os.Stat(filepath.Join(launch.path, ".git"))
		close(req.done)
		if req.workspaceID != launch.workspace.WorkspaceID || statErr != nil {
			t.Errorf("release for %s with checkout missing or mismatched: %v", req.workspaceID, statErr)
		}
	case err := <-done:
		t.Fatalf("rollback ended before release: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(launch.path); !os.IsNotExist(err) {
		t.Fatalf("checkout still present after rollback: %v", err)
	}
}

func TestRejectedLaunchKeepsCheckoutDuringObserverShutdown(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	launch, err := srv.createAgentWorktree(t.Context(), repo, nil, "shutdown-during-rollback")
	if err != nil {
		t.Fatal(err)
	}
	observer := newCheckoutObserver(srv)
	previous := srv.checkoutObserver
	srv.checkoutObserver = observer
	defer func() { srv.checkoutObserver = previous }()
	done := make(chan error, 1)
	go func() { done <- srv.rollbackAgentWorktree(t.Context(), launch) }()
	select {
	case <-observer.releases:
		close(srv.pollStop)
	case err := <-done:
		t.Fatalf("rollback ended before release: %v", err)
	}
	if err := <-done; err == nil {
		t.Error("rollback succeeded without a release acknowledgement")
	}
	if _, err := os.Stat(filepath.Join(launch.path, ".git")); err != nil {
		t.Fatal(err)
	}
}

func TestCreateAgentRejectedWorktreeRetry(t *testing.T) {
	for _, tc := range []struct {
		mode, worktree, remaining string
	}{
		{"branch-off", `{"mode":"branch-off","newBranch":"retry-me","slug":"separate-slug"}`, ""},
		{"checkout-branch", `{"mode":"checkout-branch","branch":"retry-me"}`, "retry-me"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			srv := newAgentCreateTestServer(t)
			repo := t.TempDir()
			gitInit(t, repo)
			if tc.mode == "checkout-branch" {
				gitOut(t, repo, "branch", "retry-me")
			}
			type response struct{ Status, Error, AgentID string }
			create := func(rejections int) response {
				sink := &recordingSink{}
				raw := fmt.Sprintf(`{
					"requestId":"worktree","idempotencyKey":"retry","initialPrompt":"start work",
					"worktree":%s,
					"config":{"provider":"mock","cwd":%q,"featureValues":{"mockPromptRejections":%d}}
				}`, tc.worktree, repo, rejections)
				srv.handleCreateAgent(t.Context(), sink, []byte(raw))
				return lastSessionPayload[response](t, sink, "agent.create.response")
			}
			if failed := create(1); failed.Status != "agent_create_failed" || failed.Error != "Requested mock prompt rejection" {
				t.Fatalf("expected provider rejection, got %+v", failed)
			}
			if branches := gitOut(t, repo, "branch", "--list", "retry-me*"); branches != tc.remaining {
				t.Errorf("branches after rejection = %q, want %q", branches, tc.remaining)
			}
			if trees := gitOut(t, repo, "worktree", "list", "--porcelain"); strings.Count(trees, "worktree ") != 1 {
				t.Errorf("rejected launch left worktree: %s", trees)
			}
			created := create(0)
			if created.Status != "agent_created" || created.AgentID == "" {
				t.Fatalf("retry failed: %+v", created)
			}
			if replay := create(0); replay.AgentID != created.AgentID {
				t.Fatalf("replay should return original agent, got %+v", replay)
			}
			if branches := gitOut(t, repo, "branch", "--format=%(refname:short)", "--list", "retry-me*"); branches != "retry-me" {
				t.Fatalf("expected only retry-me, got %q", branches)
			}
		})
	}
}

func TestCreateAgentFailedLaunchPreservesBranchInUse(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	other := filepath.Join(t.TempDir(), "other")
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		gitOut(t, repo, "worktree", "add", "--force", other, "shared")
		return nil, errors.New("provider unavailable")
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, []byte(`{"worktreeName":"shared","config":{"provider":"mock","cwd":`+strconv.Quote(repo)+`}}`))
	result := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if result.Status != "agent_create_failed" || !strings.Contains(result.Error, "provider unavailable") {
		t.Fatalf("expected provider failure, got %+v", result)
	}
	if _, err := os.Stat(filepath.Join(other, "f.txt")); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, other, "rev-parse", "--verify", "HEAD"); got != gitOut(t, repo, "rev-parse", "HEAD") {
		t.Fatalf("user worktree lost its branch: %s", got)
	}
}

func TestCreateAgentFailedLaunchKeepsChangedCheckout(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	gitOut(t, repo, "branch", "original")
	var path string
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		path = cfg.Cwd
		gitOut(t, path, "switch", "-c", "mine")
		return nil, errors.New("provider unavailable")
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, []byte(`{"worktree":{"mode":"checkout-branch","branch":"original"},"config":{"provider":"mock","cwd":`+strconv.Quote(repo)+`}}`))
	result := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if result.Status != "agent_create_failed" || !strings.Contains(result.Error, "provider unavailable") || !strings.Contains(result.Error, path) {
		t.Fatalf("expected provider failure and recovery path, got %+v", result)
	}
	if got := gitOut(t, path, "branch", "--show-current"); got != "mine" {
		t.Fatalf("user's checkout changed to %s", got)
	}
}

func TestCreateAgentFailedLaunchKeepsIgnoredFile(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("local.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var path string
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		path = cfg.Cwd
		if err := os.WriteFile(filepath.Join(path, "local.txt"), []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		return nil, errors.New("provider unavailable")
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, []byte(`{"worktreeName":"changed","config":{"provider":"mock","cwd":`+strconv.Quote(repo)+`}}`))
	result := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if result.Status != "agent_create_failed" || !strings.Contains(result.Error, "provider unavailable") || !strings.Contains(result.Error, path) {
		t.Fatalf("expected provider failure and recovery path, got %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(path, "local.txt")); err != nil || string(data) != "keep" {
		t.Fatalf("ignored file lost: %q, %v", data, err)
	}
	if got := gitOut(t, path, "branch", "--show-current"); got != "changed" {
		t.Fatalf("user's worktree lost its branch: %s", got)
	}
}

func TestCreateAgentBranchOffRequiresName(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, []byte(`{"initialPrompt":"start work","worktree":{"mode":"branch-off"},"config":{"provider":"mock","cwd":`+strconv.Quote(repo)+`}}`))
	result := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if result.Status != "agent_create_failed" || result.Error != "branch-off needs a new branch name" {
		t.Fatalf("unexpected unnamed branch-off response: %+v", result)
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
	srv := newAgentCreateTestServer(t)
	cwd := t.TempDir()
	session := &gatedStateSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd, Model: "e2e-fast-stream"}),
		entered:        make(chan struct{}),
		release:        make(chan struct{}),
	}
	mp := &managedAgent{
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
