package server

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// An agent working in a worktree that spawns a helper with cwd "packages/app" means that path inside
// the worktree, not inside the daemon's own directory.
func TestResolveChildCwd(t *testing.T) {
	parent := "/repo/worktrees/feat"

	if got := resolveChildCwd(parent, ""); got != parent {
		t.Fatalf("empty request = %q, want the parent", got)
	}
	if got := resolveChildCwd(parent, "packages/app"); got != filepath.Join(parent, "packages/app") {
		t.Fatalf("relative = %q", got)
	}
	// An absolute path is left alone: filepath.Join would clean away the leading slash.
	// The literal has to be absolute for the platform under test, which is what this asserts.
	absolute := "/tmp/scratch"
	if runtime.GOOS == "windows" {
		absolute = `C:\scratch`
	}
	if got := resolveChildCwd(parent, absolute); got != absolute {
		t.Fatalf("absolute = %q", got)
	}
	// ".." resolves inside the parent rather than escaping to the daemon's cwd.
	if got, want := resolveChildCwd(parent, "../other"), filepath.Join(parent, "..", "other"); got != want {
		t.Fatalf("parent-relative = %q", got)
	}
}

// `run --workspace` sends the workspace ID without a cwd. The child must work
// in the selected checkout even when its parent is running in a different one.
func TestCreateChildUsesSelectedWorkspaceDirectory(t *testing.T) {
	parentDir, targetDir := t.TempDir(), t.TempDir()
	srv := newAgentCreateTestServer(t)
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "parent", Provider: "mock", Cwd: parentDir, LastStatus: "idle",
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "target", Cwd: targetDir, Kind: "directory", DisplayName: "target",
	}); err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, []byte(`{
		"requestId":"child", "callerAgentId":"parent", "workspaceId":"target",
		"config":{"provider":"mock"}
	}`))
	result := lastSessionPayload[struct {
		Status string
		Error  string
		Agent  struct {
			Cwd         string
			WorkspaceID string
			Labels      map[string]string
		}
	}](t, sink, "agent.create.response")
	if result.Status != "agent_created" || result.Agent.WorkspaceID != "target" || result.Agent.Labels[ParentAgentIDLabel] != "parent" {
		t.Fatalf("unexpected child placement: %+v", result)
	}
	if result.Agent.Cwd != targetDir {
		t.Fatalf("child directory = %q, want selected workspace %q", result.Agent.Cwd, targetDir)
	}
}

// An explicit workspace wins over the one inferred from cwd; naming a workspace that does not exist
// is refused rather than silently placed somewhere else.
func TestCreateAgentHonoursExplicitWorkspace(t *testing.T) {
	srv := newCleanTestServer(t)
	dir := t.TempDir()
	other := store.WorkspaceRecord{
		WorkspaceID: "ws_named", Cwd: dir, DisplayName: "named", Kind: "directory",
		CreatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertWorkspace(other); err != nil {
		t.Fatal(err)
	}

	raw := []byte(`{"requestId":"r1","initialPrompt":"hi","workspaceId":"` + other.WorkspaceID +
		`","config":{"provider":"pi"}}`)
	srv.handleCreateAgent(t.Context(), &recordingSink{}, raw)

	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	var created *store.AgentRecord
	for i := range agents {
		if agents[i].Labels[ParentAgentIDLabel] == "" {
			created = &agents[i]
			break
		}
	}
	if created == nil || created.WorkspaceID != other.WorkspaceID {
		t.Fatalf("workspace = %v, want %q", created, other.WorkspaceID)
	}
}
