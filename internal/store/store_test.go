package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPersistedProviderDefaultOnlyAtRead(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "agents", "old.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const original = `{"id":"old"}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	rec, err := New(home).GetAgent("old")
	if err != nil || rec == nil || rec.Provider != "pi" {
		t.Fatalf("read = %+v, %v", rec, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != original {
		t.Fatalf("read rewrote record: %q, %v", data, err)
	}
}

// The UI may omit a broken record from a listing. A writer must still
// distinguish the target being unreadable from the owner having been deleted.
func TestUpdateAgentDistinguishesUnreadableTargetFromDeletion(t *testing.T) {
	for _, fault := range []string{"directory", "invalid-json"} {
		t.Run(fault, func(t *testing.T) {
			home := t.TempDir()
			st := New(home)
			owner := AgentRecord{ID: "owner", Provider: "mock", Cwd: t.TempDir()}
			other := AgentRecord{ID: "other", Provider: "mock", Cwd: owner.Cwd}
			for _, rec := range []AgentRecord{owner, other} {
				if err := st.UpsertAgent(rec); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(home, "agents", ProjectDirNameFromCwd(owner.Cwd), owner.ID+".json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			unreachable := func(*AgentRecord) bool {
				t.Fatal("mutation admitted without a readable owner")
				return true
			}
			if rec, updated, err := st.UpdateAgent(owner.ID, unreachable); err != nil || updated || rec != nil {
				t.Fatalf("deleted owner: record=%+v updated=%v err=%v", rec, updated, err)
			}
			if fault == "directory" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			if rec, updated, err := st.UpdateAgent(owner.ID, unreachable); err == nil || updated || rec != nil {
				t.Fatalf("unreadable owner: record=%+v updated=%v err=%v", rec, updated, err)
			}
			if _, updated, err := st.UpdateAgent(other.ID, func(*AgentRecord) bool { return true }); err != nil || !updated {
				t.Fatalf("unrelated update: updated=%v err=%v", updated, err)
			}
			if list, err := st.ListAgents(); err != nil || len(list) != 1 || list[0].ID != other.ID {
				t.Fatalf("unrelated listing: %+v err=%v", list, err)
			}
		})
	}
}

func TestStoreProjectWorkspaceAndAgentRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	st := New(tmp)

	repoDir := filepath.Join(tmp, "my-repo")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	prj, ws, err := st.EnsureWorkspaceForCwd(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if prj.Kind != "git" || ws.Kind != "local_checkout" {
		t.Fatalf("unexpected kind: prj=%s ws=%s", prj.Kind, ws.Kind)
	}

	// Idempotent second call
	prj2, ws2, err := st.EnsureWorkspaceForCwd(repoDir)
	if err != nil {
		t.Fatal(err)
	}
	if prj2.ProjectID != prj.ProjectID || ws2.WorkspaceID != ws.WorkspaceID {
		t.Fatalf("expected idempotent workspace resolution")
	}

	title := "Test Pi Agent"
	rec := AgentRecord{
		ID:          "agt_1",
		Provider:    "pi",
		Cwd:         repoDir,
		WorkspaceID: ws.WorkspaceID,
		CreatedAt:   "2026-04-20T00:00:00.000Z",
		UpdatedAt:   "2026-04-20T00:00:00.000Z",
		Title:       &title,
		LastStatus:  "idle",
	}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}

	agents, err := st.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].ID != "agt_1" || agents[0].Provider != "pi" {
		t.Fatalf("unexpected agents list: %+v", agents)
	}

	if got := ProjectDirNameFromCwd("/Users/zijie/workspace/byspace"); got != "Users-zijie-workspace-byspace" {
		t.Fatalf("unexpected sanitized dir: %q", got)
	}
}

// resolve-workspace-id-for-path.ts: exact match wins, otherwise the deepest enclosing
// workspace, and the home directory must never match (it would swallow every path).
func TestResolveWorkspaceIDForPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// os.UserHomeDir reads USERPROFILE on Windows and HOME elsewhere; both must point at the fake home.
	t.Setenv("USERPROFILE", home)
	s := New(t.TempDir())

	mk := func(id, cwd string) {
		if err := s.UpsertWorkspace(WorkspaceRecord{
			WorkspaceID: id, ProjectID: "p", Cwd: cwd, Kind: "directory",
			DisplayName: id, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	mk("ws-outer", filepath.Join(home, "work"))
	mk("ws-inner", filepath.Join(home, "work", "repo"))
	mk("ws-home", home)

	if got := s.ResolveWorkspaceIDForPath(filepath.Join(home, "work", "repo")); got != "ws-inner" {
		t.Fatalf("exact match: got %q, want ws-inner", got)
	}
	if got := s.ResolveWorkspaceIDForPath(filepath.Join(home, "work", "repo", "src")); got != "ws-inner" {
		t.Fatalf("deepest enclosing: got %q, want ws-inner", got)
	}
	if got := s.ResolveWorkspaceIDForPath(filepath.Join(home, "work", "other")); got != "ws-outer" {
		t.Fatalf("outer enclosing: got %q, want ws-outer", got)
	}
	if got := s.ResolveWorkspaceIDForPath(filepath.Join(home, "unrelated")); got != "" {
		t.Fatalf("no enclosing workspace: got %q, want empty", got)
	}
	if got := s.ResolveWorkspaceIDForPath(home); got != "ws-home" {
		// An exact match on home is legitimate; the exclusion only applies to prefix matching.
		t.Fatalf("exact home match: got %q, want ws-home", got)
	}
	if got := s.ResolveWorkspaceIDForPath(filepath.Join(home, "elsewhere")); got != "" {
		t.Fatalf("home must not act as a prefix: got %q, want empty", got)
	}
}

// home-workspace.ts re-asserts Home presentation on every boot. A record that lost its label
// stops being recognised, so Chief is no longer pinned and gains a `+` button like an ordinary
// project. Re-badging the existing record also avoids creating a duplicate Home workspace.
func TestEnsureHomeWorkspaceRestoresLostLabel(t *testing.T) {
	s := New(t.TempDir())
	if err := s.EnsureHomeWorkspace("srv_x"); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListWorkspaces()
	if len(list) != 1 {
		t.Fatalf("expected one workspace, got %d", len(list))
	}
	homeID := list[0].WorkspaceID

	// Simulate a record whose label was dropped.
	stripped := list[0]
	stripped.Labels = nil
	if err := s.UpsertWorkspace(stripped); err != nil {
		t.Fatal(err)
	}

	if err := s.EnsureHomeWorkspace("srv_x"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.ListWorkspaces()
	if len(after) != 1 {
		t.Fatalf("must re-badge the existing record, not create a duplicate: got %d", len(after))
	}
	if after[0].WorkspaceID != homeID {
		t.Fatalf("workspace id changed: %s -> %s", homeID, after[0].WorkspaceID)
	}
	hasLabel := false
	for _, lbl := range after[0].Labels {
		if lbl == HomeWorkspaceLabel {
			hasLabel = true
		}
	}
	if !hasLabel {
		t.Fatalf("label was not restored: %+v", after[0].Labels)
	}
}

// A healthy Home workspace keeps its dedicated Home label and display name across boots.
func TestEnsureHomeWorkspacePreservesHomeIdentity(t *testing.T) {
	s := New(t.TempDir())
	if err := s.EnsureHomeWorkspace("srv_x"); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListWorkspaces()
	rec := list[0]
	rec.DisplayName = "Custom Override"
	if err := s.UpsertWorkspace(rec); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureHomeWorkspace("srv_x"); err != nil {
		t.Fatal(err)
	}
	after, _ := s.ListWorkspaces()
	if after[0].DisplayName != HomeWorkspaceTitle {
		t.Fatalf("home display name = %q, want %q", after[0].DisplayName, HomeWorkspaceTitle)
	}
	if len(after) != 1 {
		t.Fatalf("expected one workspace, got %d", len(after))
	}
}

// The same directory can arrive as /tmp/x or /private/tmp/x (macOS symlink), with a trailing
// separator, or with different case. A string comparison reports it unowned, and the caller then
// creates a second workspace for a directory it already has one for.
func TestResolveWorkspaceIDForPathIsSymlinkAware(t *testing.T) {
	tmp := t.TempDir()
	store := New(filepath.Join(tmp, "byspace"))

	real := filepath.Join(tmp, "real")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot create symlinks:", err)
	}

	_, ws, err := store.EnsureWorkspaceForCwd(real)
	if err != nil {
		t.Fatal(err)
	}

	// Resolving through the symlink must find the same workspace.
	if got := store.ResolveWorkspaceIDForPath(link); got != ws.WorkspaceID {
		t.Fatalf("symlinked path resolved to %q, want %q", got, ws.WorkspaceID)
	}
	// A trailing separator must not change the answer either.
	if got := store.ResolveWorkspaceIDForPath(real + string(filepath.Separator)); got != ws.WorkspaceID {
		t.Fatalf("trailing separator resolved to %q, want %q", got, ws.WorkspaceID)
	}
}

// `daemon.listen` is the persisted network setting; the wire's network block is derived from it.
// A save must also drop the legacy derived block, or a stale allowLanAccess keeps disagreeing.
func TestPersistedListenAddrAndLegacyNetworkCleanup(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	// Seed the shape an older build wrote: a derived block and no listen.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{
  "version": 1,
  "daemon": {"network": {"allowLanAccess": true}}
}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := st.PersistedListenAddr(); got != "" {
		t.Fatalf("PersistedListenAddr = %q, want empty", got)
	}

	st.SaveDaemonConfig(map[string]any{"listen": "0.0.0.0:6777"})
	if got := st.PersistedListenAddr(); got != "0.0.0.0:6777" {
		t.Fatalf("PersistedListenAddr = %q, want the saved address", got)
	}
	if _, present := st.LoadDaemonConfig()["network"]; present {
		t.Fatal("the legacy network block must be dropped on write")
	}
}
