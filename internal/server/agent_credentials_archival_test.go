package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

func TestAgentCredentialArchivedRecordFailsClosed(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	rec := store.AgentRecord{ID: "agt_archived", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := srv.agentIDForCredential(token); !ok || id != rec.ID {
		t.Fatal("live agent credential did not authenticate")
	}
	archivedAt := time.Now().UTC().Format(time.RFC3339Nano)
	rec.ArchivedAt = &archivedAt
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if id, ok := srv.agentIDForCredential(token); ok {
		t.Errorf("archived agent credential authenticated as %q", id)
	}
	if _, err := os.Stat(srv.credentialStore().path(rec.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("archived agent credential was not revoked: %v", err)
	}
}

func TestAgentCredentialArchiveDeleteAndRestoreLifecycle(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := store.AgentRecord{ID: "agt_lifecycle_credential", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := srv.credentialStore().path(rec.ID)
	if id, ok := srv.agentIDForCredential(token); !ok || id != rec.ID {
		t.Fatalf("live credential did not authenticate: id=%q ok=%v", id, ok)
	}

	// Archiving proactively revokes the credential before any later authentication attempt.
	if err := srv.archiveAgentByID(context.Background(), rec.ID, "archive_credential"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archived credential file survived: %v", err)
	}
	if id, ok := srv.agentIDForCredential(token); ok || id != "" {
		t.Fatalf("archived credential authenticated as %q", id)
	}

	// Restoring the agent recovers with a fresh credential and rejects the revoked one.
	restored, err := srv.unarchiveAgent(context.Background(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored == nil || restored.ArchivedAt != nil {
		t.Fatalf("restored record = %+v", restored)
	}
	fresh, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == token {
		t.Fatal("restored agent reused its revoked credential")
	}
	if _, ok := srv.agentIDForCredential(token); ok {
		t.Fatal("revoked credential authenticated after restore")
	}
	if id, ok := srv.agentIDForCredential(fresh); !ok || id != rec.ID {
		t.Fatalf("restored credential did not authenticate: id=%q ok=%v", id, ok)
	}

	// Deleting the agent proactively revokes the restored credential too.
	raw, _ := json.Marshal(map[string]any{
		"type": "agent.delete.request", "requestId": "delete_credential", "agentId": rec.ID,
	})
	srv.handleDeleteAgent(context.Background(), &recordingSink{}, raw)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted agent credential file survived: %v", err)
	}
	if id, ok := srv.agentIDForCredential(fresh); ok || id != "" {
		t.Fatalf("deleted agent credential authenticated as %q", id)
	}
}

func TestAgentCredentialRuntimeExitAndCloseRevokeAndResumeRotates(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())
	var launchesMu sync.Mutex
	var launches []providers.LaunchConfig
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launchesMu.Lock()
		launches = append(launches, cfg)
		launchesMu.Unlock()
		return providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), nil
	}
	agent := createTestAgent(t, srv, map[string]any{
		"requestId": "agent_credential_exit",
		"config":    map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	launchesMu.Lock()
	firstLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	token := envValue(firstLaunch.Env, agentCredentialEnv)
	if token == "" {
		t.Fatal("agent launch did not receive a credential")
	}
	if id, ok := srv.agentIDForCredential(token); !ok || id != agent.ID {
		t.Fatalf("launched agent credential did not authenticate: id=%q ok=%v", id, ok)
	}

	// An agent process exit revokes its credential proactively.
	srv.mu.Lock()
	mp := srv.agents[agent.ID]
	srv.mu.Unlock()
	if mp == nil {
		t.Fatal("agent runtime missing before process exit")
	}
	mock, ok := mp.session.(*providers.MockSession)
	if !ok {
		t.Fatalf("runtime session = %T, want *providers.MockSession", mp.session)
	}
	mock.SimulateProcessExit("provider crashed")
	waitForCondition(t, 3*time.Second, func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.agents[agent.ID] == nil
	}, "unexpected process exit unregisters runtime")
	if _, ok := srv.agentIDForCredential(token); ok {
		t.Fatal("exited agent credential still authenticated")
	}
	if _, err := os.Stat(srv.credentialStore().path(agent.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("exited agent credential file survived: %v", err)
	}

	// Resuming the agent issues a fresh credential and rejects the exited one.
	resumeRecord, err := srv.store.GetAgent(agent.ID)
	if err != nil || resumeRecord == nil {
		t.Fatalf("resume record: %+v %v", resumeRecord, err)
	}
	if _, err := srv.startOrGetAgent(*resumeRecord); err != nil {
		t.Fatal(err)
	}
	launchesMu.Lock()
	resumedLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	resumed := envValue(resumedLaunch.Env, agentCredentialEnv)
	if resumed == "" || resumed == token {
		t.Fatalf("resumed credential = %q, want fresh credential", resumed)
	}
	if id, ok := srv.agentIDForCredential(resumed); !ok || id != agent.ID {
		t.Fatalf("resumed credential did not authenticate: id=%q ok=%v", id, ok)
	}
	if _, ok := srv.agentIDForCredential(token); ok {
		t.Fatal("exited credential authenticated after resume")
	}

	// Closing the runtime intentionally revokes the resumed credential too.
	srv.mu.Lock()
	resumedMP := srv.agents[agent.ID]
	srv.mu.Unlock()
	if resumedMP == nil {
		t.Fatal("resumed runtime missing")
	}
	if err := srv.detachAndCloseRuntime(agent.ID, resumedMP); err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.agentIDForCredential(resumed); ok {
		t.Fatal("closed runtime credential still authenticated")
	}
	if _, err := os.Stat(srv.credentialStore().path(agent.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("closed runtime credential file survived: %v", err)
	}
}

func TestAgentCredentialDaemonExitClearsStoredCredentials(t *testing.T) {
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home}))
	if err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "agt_daemon_exit", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(home, "agent-credentials"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("daemon exit left credential files behind: %v", entries)
	}
	if id, ok := newAgentCredentialStore(home).authenticate(token); ok || id != "" {
		t.Fatalf("daemon exit left credential authenticating as %q", id)
	}
}

func TestAgentCredentialArchiveEvictsActiveSession(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := store.AgentRecord{ID: "agt_ws_revoke", Cwd: t.TempDir(), Provider: "mock"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	hello := `{"type":"hello","clientId":"agent-archive-evict","clientType":"cli","protocolVersion":1,"auth":{"kind":"agentCredential","token":"` + token + `"}}`
	if err := ws.Write(ctx, websocket.MessageText, []byte(hello)); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")

	if err := srv.archiveAgentByID(context.Background(), rec.ID, "archive_ws_evict"); err != nil {
		t.Fatal(err)
	}
	for {
		_, _, err := ws.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != wsCloseAuthFailed {
			t.Fatalf("revoked agent socket close = %v, want 4401", websocket.CloseStatus(err))
		}
		break
	}
	waitForCondition(t, 3*time.Second, func() bool {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		for _, agentID := range srv.sinkAgentIDs {
			if agentID == rec.ID {
				return false
			}
		}
		return true
	}, "revoked agent session cleanup")
	if _, ok := srv.agentIDForCredential(token); ok {
		t.Fatal("revoked credential authenticated after archive")
	}
}

func TestAgentCredentialRevocationDeletionFailureFailsClosed(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	rec := &store.AgentRecord{ID: "agent-active", Provider: "mock", Cwd: t.TempDir()}
	if err := srv.store.UpsertAgent(*rec); err != nil {
		t.Fatal(err)
	}
	token, err := srv.ensureAgentCredential(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	credentials := srv.credentialStore()
	path := credentials.path(rec.ID)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(path, "blocker")
	if err := os.WriteFile(blocker, []byte("prevent removal"), 0o600); err != nil {
		t.Fatal(err)
	}
	revokeErr := credentials.revoke(rec.ID)
	if revokeErr == nil {
		t.Fatal("revoke() error = nil, want deletion failure")
	}
	if strings.Contains(revokeErr.Error(), token) {
		t.Fatal("revoke error leaked credential contents")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if agentID, ok := srv.agentIDForCredential(token); ok || agentID != "" {
		t.Fatalf("surviving credential authenticated as %q after failed deletion", agentID)
	}
}

func TestAgentCredentialAdmissionRevalidatesAgentStateBeforeRegistration(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	cases := []struct {
		name       string
		invalidate func(*testing.T, *Server, string)
	}{
		{
			name: "archive",
			invalidate: func(t *testing.T, srv *Server, agentID string) {
				t.Helper()
				if err := srv.archiveAgentByID(context.Background(), agentID, "archive_admission_race"); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "delete",
			invalidate: func(t *testing.T, srv *Server, agentID string) {
				t.Helper()
				if err := srv.commands().deleteAgent(context.Background(), agentID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "revoke",
			invalidate: func(t *testing.T, srv *Server, agentID string) {
				t.Helper()
				if err := srv.revokeAgentCredential(agentID); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			rec := store.AgentRecord{ID: "agt_admission_race_" + tc.name, Cwd: t.TempDir(), Provider: "mock"}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			token, err := srv.ensureAgentCredential(rec.ID)
			if err != nil {
				t.Fatal(err)
			}
			httpServer := httptest.NewServer(srv)
			defer httpServer.Close()

			entered := make(chan struct{})
			release := make(chan struct{})
			var enterOnce sync.Once
			var releaseOnce sync.Once
			releaseAdmission := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(releaseAdmission)
			srv.accessControl.beforeAdmission = func() {
				enterOnce.Do(func() {
					close(entered)
					<-release
				})
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer ws.CloseNow()
			hello, _ := json.Marshal(map[string]any{
				"type": "hello", "clientId": "agent-admission-race-" + tc.name, "clientType": "cli",
				"protocolVersion": WSProtocolVersion,
				"auth":            map[string]any{"kind": "agentCredential", "token": token},
			})
			if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
				t.Fatal(err)
			}
			awaitSignal(t, entered, "agent credential hello reaches the finalization gate")
			tc.invalidate(t, srv, rec.ID)
			releaseAdmission()

			_, raw, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("read hello refusal: %v", err)
			}
			var refusal helloRejectedWire
			if err := json.Unmarshal(raw, &refusal); err != nil {
				t.Fatalf("refusal frame = %s err=%v", raw, err)
			}
			if refusal.Type != "hello.rejected" || refusal.Reason != "invalid_credential" {
				t.Fatalf("refusal = %+v, want hello.rejected invalid_credential", refusal)
			}
			if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != wsCloseAuthFailed {
				t.Fatalf("rejected admission close = %d (err=%v), want %d", websocket.CloseStatus(err), err, wsCloseAuthFailed)
			}
			waitForCondition(t, 3*time.Second, func() bool {
				srv.mu.Lock()
				defer srv.mu.Unlock()
				if len(srv.connections) != 0 || len(srv.sinkAgentIDs) != 0 {
					return false
				}
				for _, session := range srv.clientSessions {
					if session.AuthMethod == "agent_credential" {
						return false
					}
				}
				return true
			}, "refused agent credential leaves no registered session or binding")
		})
	}
}
