package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// A worktree from someone else's PR must refuse setup: its byspace.json is that author's code.
func TestSetupBlockedForUntrustedWorkspace(t *testing.T) {
	tmp := t.TempDir()
	work := filepath.Join(tmp, "w")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(work, "setup-ran")
	if err := os.WriteFile(filepath.Join(work, "byspace.json"), []byte(`{"worktree":{"setup":"echo x > setup-ran"}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := newAgentCreateTestServerAt(t, filepath.Join(tmp, "home"))

	_, wsr, err := srv.store.EnsureWorkspaceForCwd(work)
	if err != nil {
		t.Fatal(err)
	}
	wsr.UntrustedSource = &store.UntrustedSource{
		Kind: "change_request", Forge: "github", Number: 5, HeadRepository: "attacker/fork",
	}
	if err := srv.store.UpsertWorkspace(wsr); err != nil {
		t.Fatal(err)
	}

	_, source, gateErr := srv.automationTarget(wsr.WorkspaceID)
	if source == nil {
		t.Fatal("expected the workspace to be blocked")
	}
	if gateErr == nil || gateErr.Error() == "" {
		t.Fatal("expected an explanation naming the change request")
	}

	// runWorkspaceSetup must not execute the command, and must record "blocked".
	srv.runWorkspaceSetup(wsr.WorkspaceID, work, "main", []string{"echo x > setup-ran"})
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("setup ran despite the block")
	}
	srv.mu.Lock()
	snap := srv.setupSnapshots[wsr.WorkspaceID]
	srv.mu.Unlock()
	if snap == nil || snap.Status != "blocked" {
		t.Fatalf("expected a blocked snapshot, got %+v", snap)
	}
}

// Without the marker the same workspace is allowed.
func TestSetupAllowedForTrustedWorkspace(t *testing.T) {
	tmp := t.TempDir()
	work := filepath.Join(tmp, "w")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newAgentCreateTestServerAt(t, filepath.Join(tmp, "home"))
	_, wsr, err := srv.store.EnsureWorkspaceForCwd(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.automationTarget(wsr.WorkspaceID); err != nil {
		t.Fatal("an ordinary workspace must not be blocked")
	}
}

// The banner links to the change request instead of showing a bare failure, so the progress
// payload must name it. `blockedSource` is optional, not nullable: a null fails validation and
// the client shows no banner at all.
func TestSetupProgressNamesTheBlockingChangeRequest(t *testing.T) {
	tmp := t.TempDir()
	work := filepath.Join(tmp, "w")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := newAgentCreateTestServerAt(t, filepath.Join(tmp, "home"))

	_, wsr, err := srv.store.EnsureWorkspaceForCwd(work)
	if err != nil {
		t.Fatal(err)
	}
	wsr.UntrustedSource = &store.UntrustedSource{
		Kind: "change_request", Forge: "github", Number: 12, HeadRepository: "someone/fork",
	}
	if err := srv.store.UpsertWorkspace(wsr); err != nil {
		t.Fatal(err)
	}

	srv.runWorkspaceSetup(wsr.WorkspaceID, work, "main", []string{"echo x"})

	srv.mu.Lock()
	snap := srv.setupSnapshots[wsr.WorkspaceID]
	srv.mu.Unlock()
	if snap == nil || snap.Status != "blocked" {
		t.Fatalf("expected a blocked snapshot, got %+v", snap)
	}
	payload := blockedSourcePayload(snap.BlockedSource)
	source, ok := payload.(map[string]any)
	if !ok {
		t.Fatalf("blockedSource missing: %+v", payload)
	}
	if source["number"] != 12 || source["headRepository"] != "someone/fork" || source["kind"] != "change_request" {
		t.Fatalf("payload: %+v", source)
	}

	// A run with no gate must not send the key at all.
	if blockedSourcePayload(nil) != nil {
		t.Fatal("no gate must produce no blockedSource")
	}
}

func testCheckoutAutomationAlias(t *testing.T, link func(*testing.T, string, string)) {
	repo := t.TempDir()
	gitInit(t, repo)
	alias := filepath.Join(t.TempDir(), "alias")
	link(t, alias, repo)
	srv := newIsolatedTestServer(t, t.TempDir())
	_, old, err := srv.store.EnsureWorkspaceForCwd(repo)
	if err != nil {
		t.Fatal(err)
	}
	old.ApprovedSource = &store.UntrustedSource{CheckoutID: "old", Kind: "change_request", Forge: "gitea", Number: 7, HeadRepository: "unknown repository"}
	if err := srv.store.UpsertWorkspace(old); err != nil {
		t.Fatal(err)
	}
	archived, err := srv.store.ArchiveWorkspace(old.WorkspaceID, "2026-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	metadata := workspace.WorktreeMetadataPath(repo)
	if err := os.MkdirAll(filepath.Dir(metadata), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metadata, []byte(`{"version":2,"baseRefName":"main","untrustedSource":{"checkoutId":"current","kind":"change_request","forge":"gitea","number":7,"headRepository":"unknown repository"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := srv.unarchiveWorkspaceRecord(t.Context(), *archived); err != nil {
		t.Fatal(err)
	}
	status := &recordingSink{}
	srv.handleWorkspaceSetupProject(t.Context(), status, "workspace.setup.get_status.request", request(t, map[string]any{"workspaceId": old.WorkspaceID, "requestId": "reconnect"}))
	snapshot := decodeLastSessionPayload(t, status, "workspace.setup.get_status.response")["snapshot"].(map[string]any)
	if snapshot["status"] != "blocked" {
		t.Fatal(snapshot)
	}
	if _, err := srv.store.ArchiveWorkspace(old.WorkspaceID, "2026-01-02T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	created, err := (&commandPort{s: srv}).createWorkspace(t.Context(), workspaceCreateInput{Path: alias})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Workspace.WorkspaceID
	if err := os.WriteFile(filepath.Join(repo, "byspace.json"), []byte(`{"worktree":{"setup":["echo approved > setup-ran"]},"scripts":{"dev":{"command":"echo bad > script-ran"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv.runWorkspaceSetup(id, alias, "main", []string{"echo bad > setup-ran"})
	if _, err := srv.startWorkspaceScript(t.Context(), id, "dev"); err == nil || !strings.Contains(err.Error(), "PR #7") {
		t.Fatalf("script denial: %v", err)
	}
	for _, name := range []string{"setup-ran", "script-ran"} {
		if _, err := os.Stat(filepath.Join(repo, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s: %v", name, err)
		}
	}
	sink := &recordingSink{}
	t.Cleanup(func() {
		if err := srv.stopWorkspaceSetup(id); err != nil {
			t.Errorf("stop approved setup: %v", err)
		}
	})
	srv.handleWorkspaceSetupProject(t.Context(), sink, "workspace.setup.run.request", request(t, map[string]any{"requestId": "approve", "workspaceId": id, "approveSource": snapshot["blockedSource"]}))
	if response := decodeLastSessionPayload(t, sink, "workspace.setup.run.response"); response["started"] != true {
		t.Fatalf("approval: %v", response)
	}
	// The request registers the run synchronously. A fast run may already have
	// finished and removed itself before we look it up.
	srv.setupRunsMu.Lock()
	run := srv.setupRuns[id]
	srv.setupRunsMu.Unlock()
	timedOut := false
	if run != nil {
		select {
		case <-run.done:
		case <-time.After(10 * time.Second):
			timedOut = true
		}
	}
	poll := &recordingSink{}
	srv.handleWorkspaceSetupProject(t.Context(), poll, "workspace.setup.get_status.request", request(t, map[string]any{"workspaceId": id, "requestId": "poll"}))
	result, _ := decodeLastSessionPayload(t, poll, "workspace.setup.get_status.response")["snapshot"].(map[string]any)
	if timedOut {
		t.Fatalf("timed out waiting for approved setup after 10s, last snapshot: %v", result)
	}
	if result["status"] != "completed" {
		t.Fatalf("approved setup did not complete, last snapshot: %v", result)
	}
	if _, err := os.Stat(filepath.Join(repo, "setup-ran")); err != nil {
		t.Fatal(err)
	}
	meta := workspace.ReadWorktreeMetadata(repo)
	meta.UntrustedSource.CheckoutID = "replacement"
	if err := workspace.WriteWorktreeMetadata(repo, *meta); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.startWorkspaceScript(t.Context(), id, "dev"); err == nil || !strings.Contains(err.Error(), "PR #7") {
		t.Fatalf("replacement script: %v", err)
	}
	for _, approval := range []any{snapshot["blockedSource"], nil, nil} {
		stale := &recordingSink{}
		srv.handleWorkspaceSetupProject(t.Context(), stale, "workspace.setup.run.request", request(t, map[string]any{"requestId": "stale", "workspaceId": id, "approveSource": approval}))
		if response := decodeLastSessionPayload(t, stale, "workspace.setup.run.response"); response["started"] != false {
			t.Fatal(response)
		}
	}
	meta.UntrustedSource.CheckoutID = "current"
	if err := workspace.WriteWorktreeMetadata(repo, *meta); err != nil {
		t.Fatal(err)
	}
	status = &recordingSink{}
	srv.handleWorkspaceSetupProject(t.Context(), status, "workspace.setup.get_status.request", request(t, map[string]any{"workspaceId": id, "requestId": "restored"}))
	if result := decodeLastSessionPayload(t, status, "workspace.setup.get_status.response"); result["snapshot"].(map[string]any)["status"] != "completed" {
		t.Fatal(result)
	}
}

func TestGiteaCheckoutWithoutHeadIdentity(t *testing.T) {
	bin := t.TempDir()
	name, body := "tea", "#!/bin/sh\ncat \"$FIXTURE_PR\"\n"
	if runtime.GOOS == "windows" {
		name, body = "tea.cmd", "@type \"%FIXTURE_PR%\"\r\n"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(bin, "pr.json")
	if err := os.WriteFile(fixture, []byte(`{"head":{"ref":"incoming"},"base":{"ref":"main","repo":{"id":123}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FIXTURE_PR", fixture)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	repo := t.TempDir()
	gitInit(t, repo)
	git := func(args ...string) {
		t.Helper()
		if _, err := workspace.Git(t.Context(), repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	const remote = "https://gitea.com/example/fixture.git"
	git("remote", "add", "origin", remote)
	git("config", "url."+filepath.ToSlash(repo)+".insteadOf", remote)
	git("update-ref", "refs/heads/incoming", "HEAD")
	srv := newIsolatedTestServer(t, t.TempDir())
	rec, _, err := srv.createWorktreeWorkspaceWithSetup(t.Context(), repo, workspace.WorktreeIntentInput{WorktreeSlug: "review", Action: "checkout", CheckoutSource: &workspace.CheckoutSource{Kind: "change_request", Forge: "gitea", Number: 7}}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	meta := workspace.ReadWorktreeMetadata(rec.Cwd)
	if meta == nil || !meta.UntrustedSource.IsBlocked() || meta.UntrustedSource.Number != 7 || meta.UntrustedSource.Forge != "gitea" || meta.UntrustedSource.HeadRepository != "unknown repository" {
		t.Fatalf("missing checkout provenance: %+v", meta)
	}
	if err := os.WriteFile(filepath.Join(rec.Cwd, "byspace.json"), []byte(`{"worktree":{"setup":["echo bad > setup-ran"],"teardown":["exit 7"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv.runWorkspaceSetup(rec.WorkspaceID, rec.Cwd, "incoming", workspace.ReadSetupCommands(rec.Cwd))
	if _, err := os.Stat(filepath.Join(rec.Cwd, "setup-ran")); !os.IsNotExist(err) {
		t.Fatalf("unexpected setup: %v", err)
	}
	sink := &recordingSink{}
	srv.handleWorkspaceMutation(t.Context(), sink, "workspace.archive.request", request(t, map[string]any{"workspaceId": rec.WorkspaceID, "requestId": "archive", "force": true}))()
	result := decodeLastSessionPayload(t, sink, "workspace.archive.response")
	if result["error"] != nil || result["directoryLeftBehind"] != nil || result["archivedAt"] == nil {
		t.Fatalf("teardown was not skipped: %v", result)
	}
}

func TestAgentCheckoutPRRequiresConsent(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	gitIn(t, repo, "update-ref", "refs/pull/9/head", "HEAD")
	srv := newIsolatedTestServer(t, t.TempDir())
	launch, err := srv.createAgentWorktree(t.Context(), repo, &agentWorktreeRequest{Mode: "checkout-pr", PrNumber: 9}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.startWorkspaceScript(t.Context(), launch.workspace.WorkspaceID, "dev"); err == nil || !strings.Contains(err.Error(), "PR #9") {
		t.Fatalf("unverified agent PR: %v", err)
	}
	if err := srv.rollbackAgentWorktree(t.Context(), launch); err != nil {
		t.Fatal(err)
	}
}
