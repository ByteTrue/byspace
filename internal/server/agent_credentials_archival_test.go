package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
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
