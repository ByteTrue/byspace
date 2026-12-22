package cli

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
	"golang.org/x/crypto/bcrypt"
)

func uncertainAgentCLI(t *testing.T) (agentCLI, *server.Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BYSPACE_HOME", home)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	t.Setenv("BYSPACE_AGENT_ID", "")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte("isolated"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Store().SetDaemonPasswordHash(string(hash)); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{
		ID:             "uncertain-cli-agent",
		Provider:       "mock",
		Cwd:            t.TempDir(),
		CreatedAt:      "2026-01-01T00:00:00Z",
		UpdatedAt:      "2026-01-01T00:00:00Z",
		LastActivityAt: "2026-01-01T00:00:00Z",
		LastStatus:     "closed",
		Labels:         map[string]string{},
		Persistence:    &store.AgentPersistenceHandle{Provider: "mock", SessionID: "cli-session", NativeHandle: "cli-session"},
		ProviderHistory: &store.ProviderHistory{
			ContextPending:   true,
			ContextAttemptID: "uncertain-attempt-cli",
			Context:          "private prior context",
		},
	}
	if err := srv.Store().UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return agentCLI{addr: strings.TrimPrefix(ts.URL, "http://"), id: rec.ID}, srv
}

func TestAgentCLIResolveHandoffRequiresExplicitConfirmation(t *testing.T) {
	c, srv := uncertainAgentCLI(t)
	if got := c.json(t, 1, "resolve-handoff"); !strings.Contains(got["error"].(string), "explicit confirmation") {
		t.Fatalf("missing confirmation: %v", got)
	}
	if got := c.json(t, 1, "resolve-handoff", "--continue-without-resending-context", "--attempt-id", "stale-attempt"); !strings.Contains(got["error"].(string), "attempt changed") {
		t.Fatalf("stale attempt: %v", got)
	}
	rec, err := srv.Store().GetAgent(c.id)
	if err != nil || rec == nil || !rec.ProviderHistory.ContextPending || rec.ProviderHistory.ContextAttemptID != "uncertain-attempt-cli" {
		t.Fatal("rejected CLI resolution changed state", err)
	}
	got := c.json(t, 0, "resolve-handoff", "--continue-without-resending-context", "--attempt-id", "uncertain-attempt-cli")
	if got["resolved"] != true || got["agentId"] != c.id {
		t.Fatalf("resolve output: %v", got)
	}
	rec, err = srv.Store().GetAgent(c.id)
	if err != nil || rec == nil || rec.ProviderHistory.ContextPending || rec.ProviderHistory.ContextAttemptID != "" {
		t.Fatal("CLI resolution was not persisted", err)
	}
	if rec.Persistence == nil || rec.Persistence.SessionID != "cli-session" {
		t.Fatal("CLI resolution changed persistence", err)
	}
	if again := c.json(t, 1, "resolve-handoff", "--continue-without-resending-context"); !strings.Contains(again["error"].(string), "no uncertain provider handoff") {
		t.Fatalf("already resolved accepted: %v", again)
	}
}
