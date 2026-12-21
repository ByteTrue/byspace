package server

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestArchiveWorktreeRemovalWaitsForCreationRegistration(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	targetPath, _, err := workspace.WorktreePath(context.Background(), repo, srv.worktreesBaseDir(), "creation-race")
	if err != nil {
		t.Fatal(err)
	}
	created := make(chan struct{})
	releaseRegistration := make(chan struct{})
	srv.beforeWorktreeWorkspaceRegister = func(path string) {
		if path == targetPath {
			close(created)
			<-releaseRegistration
		}
	}
	type creationResult struct {
		workspace store.WorkspaceRecord
		err       error
	}
	creationDone := make(chan creationResult, 1)
	go func() {
		ws, _, err := srv.createWorktreeWorkspace(context.Background(), repo, workspace.WorktreeIntentInput{WorktreeSlug: "creation-race"}, nil)
		creationDone <- creationResult{workspace: ws, err: err}
	}()
	select {
	case <-created:
	case result := <-creationDone:
		t.Fatalf("creation returned before registration: %+v", result)
	case <-time.After(30 * time.Second):
		close(releaseRegistration)
		t.Fatal("worktree creation did not reach registration")
	}

	removal := make(chan *directoryLeftBehind, 1)
	go func() {
		removal <- srv.removeArchivedWorktree(t.Context(), store.WorkspaceRecord{Cwd: targetPath, IsBySpaceOwnedWorktree: true}, false)
	}()
	close(releaseRegistration)
	creation := <-creationDone
	if creation.err != nil {
		t.Fatalf("createWorktreeWorkspace() error = %v", creation.err)
	}
	if left := <-removal; left != nil {
		t.Fatalf("reclaimed directory reported as failure: %+v", left)
	}
	if rec, ok := srv.workspaceRecord(creation.workspace.WorkspaceID); !ok || rec.ArchivedAt != nil {
		t.Fatal("created workspace is not active after cleanup")
	}
	if _, err := os.Stat(targetPath); err != nil {
		t.Fatalf("created worktree is missing: %v", err)
	}
}

func TestArchiveWorktreeRemovalWaitsForNestedWorkspaceActivation(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	targetPath := filepath.Join(srv.worktreesBaseDir(), "repo", "nested-race")
	nestedPath := filepath.Join(targetPath, "subdir")
	if err := os.MkdirAll(nestedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	activating := make(chan struct{})
	releaseRegistration := make(chan struct{})
	srv.beforeWorktreeWorkspaceRegister = func(path string) {
		if path == nestedPath {
			close(activating)
			<-releaseRegistration
		}
	}
	activationDone := make(chan error, 1)
	go func() {
		_, _, err := srv.ensureWorkspaceForCwd(nestedPath)
		activationDone <- err
	}()
	select {
	case <-activating:
	case <-time.After(5 * time.Second):
		t.Fatal("nested workspace did not reach registration")
	}

	removal := make(chan *directoryLeftBehind, 1)
	go func() {
		removal <- srv.removeArchivedWorktree(t.Context(), store.WorkspaceRecord{Cwd: targetPath, IsBySpaceOwnedWorktree: true}, false)
	}()
	close(releaseRegistration)
	if err := <-activationDone; err != nil {
		t.Fatalf("ensureWorkspaceForCwd() error = %v", err)
	}
	if left := <-removal; left != nil {
		t.Fatalf("reclaimed directory reported as failure: %+v", left)
	}
	if _, err := os.Stat(targetPath); err != nil {
		t.Fatalf("nested workspace worktree is missing: %v", err)
	}
}

func TestWorktreeLifecycleKeyStableAcrossCreation(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path := filepath.Join(link, "repo", "new-worktree")
	before := worktreeLifecycleKey(path)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if after := worktreeLifecycleKey(path); after != before {
		t.Fatalf("key changed across creation: before %q, after %q", before, after)
	}
}

func TestCreateAgentStructuredWorktreeWinsOverSimpleName(t *testing.T) {
	srv := newTunnelTestServer(t, false)
	repo := t.TempDir()
	gitInit(t, repo)
	raw := []byte(`{"requestId":"combined-worktree","initialPrompt":"work","worktreeName":"simple-target","worktree":{"mode":"branch-off","newBranch":"structured-target"},"config":{"provider":"pi","cwd":` + strconv.Quote(repo) + `}}`)
	srv.handleCreateAgent(t.Context(), &recordingSink{}, raw)
	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 {
		t.Fatalf("agents = %d, want 1", len(agents))
	}
	expected, _, err := workspace.WorktreePath(context.Background(), repo, srv.worktreesBaseDir(), "structured-target")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(agents[0].Cwd) != filepath.Clean(expected) {
		t.Fatalf("agent cwd = %q, want structured worktree %q", agents[0].Cwd, expected)
	}
	simple, _, err := workspace.WorktreePath(context.Background(), repo, srv.worktreesBaseDir(), "simple-target")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(simple); !os.IsNotExist(err) {
		t.Fatalf("simple worktree was also created at %q", simple)
	}
}

func TestCreateWorktreeReactivatesManagedSourceBeforeCreation(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	sourcePath, _, err := workspace.CreateWorktree(context.Background(), repo, srv.worktreesBaseDir(), "managed-source", "")
	if err != nil {
		t.Fatal(err)
	}
	_, source, err := srv.store.EnsureWorkspaceForCwd(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt := "2026-01-01T00:00:00Z"
	source.ArchivedAt = &archivedAt
	source.Kind = "worktree"
	source.WorktreeRoot = &sourcePath
	source.IsBySpaceOwnedWorktree = true
	if err := srv.store.UpsertWorkspace(source); err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.createWorktreeWorkspace(context.Background(), sourcePath, workspace.WorktreeIntentInput{WorktreeSlug: "created-from-source"}, nil); err != nil {
		t.Fatalf("createWorktreeWorkspace() error = %v", err)
	}
	source, ok := srv.workspaceRecord(source.WorkspaceID)
	if !ok || source.ArchivedAt != nil {
		t.Fatalf("managed source was not reactivated: %+v", source)
	}
}
