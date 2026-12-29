package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func newWorktreeArchiveTestServer(t *testing.T) *Server {
	t.Helper()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "test", PiCommand: "unused"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestArchiveRechecksUncommittedWorkBeforeTeardown(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, srv)
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "changed", Cwd: path, DisplayName: "changed", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "new-work.txt")
	if err := os.WriteFile(file, []byte("uncommitted"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := func(force bool) map[string]any {
		sink := &recordingSink{}
		raw, _ := json.Marshal(map[string]any{"requestId": "r", "workspaceId": "changed", "force": force})
		srv.handleWorkspaceMutation(t.Context(), sink, "workspace.archive.request", raw)()
		return decodeLastSessionPayload(t, sink, "workspace.archive.response")
	}
	if blocked := archive(false); blocked["error"] == nil || blocked["archivedAt"] != nil || blocked["requiresConfirmation"] != true {
		t.Fatalf("expected confirmation before deleting new work: %+v", blocked)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "uncommitted" {
		t.Fatalf("new work lost: %q, %v", data, err)
	}
	if result := archive(true); result["error"] != nil || result["archivedAt"] == nil || result["directoryLeftBehind"] != nil {
		t.Fatalf("confirmed archive: %+v", result)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("confirmed checkout was not removed: %v", err)
	}
}

func TestArchiveReportsFinalDirectoryOutcome(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, srv)
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "locked", Cwd: path, DisplayName: "locked", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}
	srv.deleteOwnedWorktree = func(_ context.Context, _, _ string, guard func() error) error {
		if err := guard(); err != nil {
			return err
		}
		return errors.New("directory locked")
	}
	sink := &recordingSink{}
	srv.handleWorkspaceMutation(t.Context(), sink, "workspace.archive.request", []byte(`{"requestId":"a","workspaceId":"locked"}`))()
	payload := decodeLastSessionPayload(t, sink, "workspace.archive.response")
	left, _ := payload["directoryLeftBehind"].(map[string]any)
	if payload["error"] != nil || payload["archivedAt"] == nil || left["path"] != path || left["reason"] != "directory locked" {
		t.Fatalf("expected successful archive and final diagnostic: %+v", payload)
	}
	if _, pending := payload["directoryCleanupPending"]; pending {
		t.Fatal("a final outcome must not promise further cleanup")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveSkipsTeardownForUntrustedCheckout(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, srv)
	if err := os.WriteFile(filepath.Join(path, "byspace.json"), []byte(`{"worktree":{"teardown":["exit 7"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "pr", Cwd: path, DisplayName: "PR", Kind: "worktree", CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
		UntrustedSource: &store.UntrustedSource{Kind: "change_request", HeadRepository: "fork/project"},
	}); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleWorkspaceMutation(t.Context(), sink, "workspace.archive.request", []byte(`{"requestId":"pr","workspaceId":"pr","force":true}`))()
	payload := decodeLastSessionPayload(t, sink, "workspace.archive.response")
	if payload["error"] != nil || payload["directoryLeftBehind"] != nil || payload["archivedAt"] == nil {
		t.Fatalf("untrusted automation must stay disabled: %+v", payload)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("managed worktree still exists: %v", err)
	}
}

func TestArchiveWorkspacesReportsTeardownFailure(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := filepath.Join(srv.worktreesBaseDir(), "repo", "teardown-failed")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "byspace.json"), []byte(`{"worktree":{"teardown":["exit 7"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws_1", Cwd: path, DisplayName: "w", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}

	left, err := srv.archiveWorkspaces(t.Context(), []string{"ws_1"}, "2026-02-01T00:00:00Z")
	if err != nil || left == nil || left.Path != path || !strings.Contains(left.Reason, "teardown command failed") {
		t.Fatalf("archive outcome = %+v, error = %v", left, err)
	}
	rec, ok := srv.workspaceRecord("ws_1")
	if !ok || rec.ArchivedAt == nil {
		t.Fatal("workspace was not archived after teardown failure")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree removed after teardown failure: %v", err)
	}
}

func TestWorktreeCleanupStopsWhenPathIsReclaimed(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := filepath.Join(srv.worktreesBaseDir(), "repo", "reclaimed")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "active", Cwd: path, DisplayName: "active", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}

	err := srv.deleteWorktreeCleanupTarget(context.Background(), worktreeCleanupTarget{path: path})
	if !errors.Is(err, errWorktreeStillReferenced) {
		t.Fatalf("deleteWorktreeCleanupTarget() error = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("reclaimed worktree was removed: %v", err)
	}
}

func TestWorktreeCleanupRefusesForeignPath(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := filepath.Join(t.TempDir(), "user-checkout")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}

	err := srv.deleteWorktreeCleanupTarget(context.Background(), worktreeCleanupTarget{path: path})
	if err == nil || !strings.Contains(err.Error(), "outside BySpace management") {
		t.Fatalf("deleteWorktreeCleanupTarget() error = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign checkout was removed: %v", err)
	}
}

func TestArchiveDoesNotHoldLifecycleLockDuringTeardown(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := filepath.Join(srv.worktreesBaseDir(), "repo", "reentrant-teardown")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(t.TempDir(), "started")
	release := filepath.Join(t.TempDir(), "release")
	var command string
	if runtime.GOOS == "windows" {
		command = fmt.Sprintf("Set-Content -LiteralPath '%s' -Value started; while (-not (Test-Path -LiteralPath '%s')) { Start-Sleep -Milliseconds 20 }", started, release)
	} else {
		command = fmt.Sprintf("touch '%s'; while [ ! -f '%s' ]; do sleep 0.02; done", started, release)
	}
	config, err := json.Marshal(map[string]any{"worktree": map[string]any{"teardown": []string{command}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "byspace.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws_1", Cwd: path, DisplayName: "w", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}
	// Stop the shell and join both workers before TempDir removes the checkout,
	// even if the shell never signals readiness or the lock check fails.
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	archiveDone := make(chan struct{})
	var left *directoryLeftBehind
	var archiveErr error
	workers.Go(func() {
		left, archiveErr = srv.archiveWorkspaces(ctx, []string{"ws_1"}, "2026-02-01T00:00:00Z")
		close(archiveDone)
	})
	// Allow for archive preflight and cold shell startup before timing the lock.
	startup := time.After(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-archiveDone:
			t.Fatalf("archive finished before teardown started: left=%+v err=%v", left, archiveErr)
		case <-startup:
			t.Fatal("teardown did not start")
		case <-time.After(20 * time.Millisecond):
		}
	}
	lockAcquired := make(chan struct{})
	workers.Go(func() {
		unlock := srv.lockWorktreeLifecycle(path)
		unlock()
		close(lockAcquired)
	})
	select {
	case <-lockAcquired:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("archive held the lifecycle lock while teardown was running")
	}
	select {
	case <-archiveDone:
		t.Fatalf("archive finished before teardown was released: left=%+v err=%v", left, archiveErr)
	default:
	}
	if err := os.WriteFile(release, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-archiveDone:
		if archiveErr != nil {
			t.Fatalf("archiveWorkspaces() error = %v", archiveErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("archive did not finish after teardown completed")
	}
}

func TestOrdinaryArchiveRetainsLockedWorktree(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, srv)
	runGitOut(t, path, "worktree", "lock", "--reason", "keep for review", path)
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "locked", Cwd: path, DisplayName: "locked", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleWorkspaceMutation(t.Context(), sink, "workspace.archive.request", []byte(`{"requestId":"a","workspaceId":"locked"}`))()
	payload := decodeLastSessionPayload(t, sink, "workspace.archive.response")
	left, _ := payload["directoryLeftBehind"].(map[string]any)
	rec, ok := srv.workspaceRecord("locked")
	reason, _ := left["reason"].(string)
	archived := ok && rec.ArchivedAt != nil
	if !archived {
		t.Fatalf("archive not persisted: %+v", rec)
	}
	acknowledged := payload["archivedAt"] == *rec.ArchivedAt && payload["error"] == nil
	if !acknowledged {
		t.Fatalf("archive response: %+v", payload)
	}
	warned := left["path"] == path && reason != ""
	if !warned {
		t.Fatalf("expected retained directory warning, got %+v", payload)
	}
	if _, err := os.Stat(filepath.Join(path, "f.txt")); err != nil {
		t.Fatal(err)
	}
	if listing := runGitOut(t, path, "worktree", "list", "--porcelain"); !strings.Contains(listing, "locked keep for review") {
		t.Fatalf("lost worktree lock: %s", listing)
	}
}

// Ordinary archive follows Git's clean-worktree semantics. Ignored files
// (including local-only data) are disposable along with the checkout.
func TestOrdinaryArchiveUsesGitIgnoredFileSemantics(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, srv)
	gitDir := runGitOut(t, path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err := os.WriteFile(filepath.Join(gitDir, "info", "exclude"), []byte("/ignored-only.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(path, "ignored-only.txt")
	if err := os.WriteFile(marker, []byte("unique to this fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := runGitOut(t, path, "status", "--ignored", "--porcelain"); got != "!! ignored-only.txt" {
		t.Fatal(got)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ignored", Cwd: path, DisplayName: "ignored", Kind: "worktree",
		CreatedAt: "2026-01-01T00:00:00Z", WorktreeRoot: &path, IsBySpaceOwnedWorktree: true,
	}); err != nil {
		t.Fatal(err)
	}
	left, err := srv.archiveWorkspaces(t.Context(), []string{"ignored"}, "2026-02-01T00:00:00Z")
	removed := err == nil && left == nil
	if !removed {
		t.Fatalf("archive: %+v, %v", left, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("checkout still present: %v", err)
	}
	if listing := runGitOut(t, filepath.Dir(gitDir), "worktree", "list", "--porcelain"); strings.Contains(listing, "branch refs/heads/feature/x") {
		t.Fatalf("registration remains: %s", listing)
	}
}
