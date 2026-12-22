package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func runGitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := proc.Command("git", args...)
	cmd.Dir = dir
	setTestGitIdentity(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func newBranchRenameTestServer(t *testing.T) *Server {
	t.Helper()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func TestWorkspaceDescriptorDerivesNameFromRuntimeState(t *testing.T) {
	srv := newBranchRenameTestServer(t)
	if err := srv.store.EnsureHomeWorkspace("srv_1"); err != nil {
		t.Fatal(err)
	}

	// 1. Chief keeps its Home identity.
	workspaces, err := srv.store.ListWorkspaces()
	if err != nil || len(workspaces) == 0 {
		t.Fatalf("workspaces = %+v, err = %v", workspaces, err)
	}
	homeWS := workspaces[0]
	homePrj, ok := srv.projectForWorkspace(homeWS.ProjectID)
	if !ok {
		t.Fatal("missing home project")
	}
	homeDesc := buildWorkspaceDescriptor(homeWS, homePrj)
	if homeDesc["name"] != store.HomeWorkspaceTitle {
		t.Fatalf("home descriptor name = %v, want %q", homeDesc["name"], store.HomeWorkspaceTitle)
	}
	if _, hasTitle := homeDesc["title"]; hasTitle {
		t.Fatalf("descriptor unexpectedly carried title key: %v", homeDesc["title"])
	}

	// 2. Non-Git workspace derives from Project display name (custom name wins).
	nonGitDir := filepath.Join(t.TempDir(), "plain-notes")
	if err := os.MkdirAll(nonGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nonGitPrj, nonGitWS, err := srv.store.CreateWorkspaceForDirectory(nonGitDir, "")
	if err != nil {
		t.Fatal(err)
	}
	nonGitDesc := buildWorkspaceDescriptor(nonGitWS, nonGitPrj)
	if nonGitDesc["name"] != "plain-notes" {
		t.Fatalf("non-git descriptor name = %v, want plain-notes", nonGitDesc["name"])
	}
	customProject := "Notes Custom"
	nonGitPrj.CustomName = &customProject
	if desc := buildWorkspaceDescriptor(nonGitWS, nonGitPrj); desc["name"] != customProject {
		t.Fatalf("non-git custom project name = %v, want %q", desc["name"], customProject)
	}

	// 3. Git workspace derives from branch, and detached HEAD derives from short commit SHA.
	repo := filepath.Join(t.TempDir(), "git-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, repo, "init", "-q", "-b", "main")
	runGitOut(t, repo, "config", "user.email", "test@example.com")
	runGitOut(t, repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, repo, "add", "f.txt")
	runGitOut(t, repo, "commit", "-qm", "init")
	shortSHA := runGitOut(t, repo, "rev-parse", "--short", "HEAD")

	gitPrj, gitWS, err := srv.store.CreateWorkspaceForDirectory(repo, "")
	if err != nil {
		t.Fatal(err)
	}
	gitDesc := buildWorkspaceDescriptor(gitWS, gitPrj)
	if gitDesc["name"] != "main" {
		t.Fatalf("git descriptor name = %v, want main", gitDesc["name"])
	}

	runGitOut(t, repo, "checkout", "-q", "--detach")
	srv.refreshWorkspacePlacementAtCwd(context.Background(), repo)
	reconciled := srv.findWorkspaceRecord(gitWS.WorkspaceID)
	if reconciled == nil {
		t.Fatal("missing workspace after detach")
	}
	detachedDesc := buildWorkspaceDescriptor(*reconciled, gitPrj)
	if detachedDesc["name"] != shortSHA {
		t.Fatalf("detached HEAD descriptor name = %v, want short SHA %q", detachedDesc["name"], shortSHA)
	}
}

func TestCheckoutRenameBranchGuardsAndRefresh(t *testing.T) {
	srv := newBranchRenameTestServer(t)
	bareRemote := filepath.Join(t.TempDir(), "remote.git")
	runGitOut(t, filepath.Dir(bareRemote), "init", "-q", "--bare", bareRemote)

	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, repo, "init", "-q", "-b", "main")
	runGitOut(t, repo, "config", "user.email", "test@example.com")
	runGitOut(t, repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, repo, "add", "README.md")
	runGitOut(t, repo, "commit", "-qm", "init")
	runGitOut(t, repo, "remote", "add", "origin", bareRemote)
	runGitOut(t, repo, "push", "-q", "-u", "origin", "main")

	prj, localWS, err := srv.store.CreateWorkspaceForDirectory(repo, "")
	if err != nil {
		t.Fatal(err)
	}

	// Default / upstream branch ("main") must be refused.
	renameMainSink := &recordingSink{}
	renameMainRaw, _ := json.Marshal(map[string]any{
		"requestId": "rb_main",
		"cwd":       repo,
		"branch":    "feat/other",
	})
	srv.handleGitParityOps(context.Background(), renameMainSink, "checkout.rename_branch.request", renameMainRaw)
	mainResp := decodeLastSessionPayload(t, renameMainSink, "checkout.rename_branch.response")
	if mainResp["success"] != false {
		t.Fatalf("expected default branch rename refusal, got %+v", mainResp)
	}

	// Non-git directory must be refused.
	plainDir := t.TempDir()
	plainSink := &recordingSink{}
	plainRaw, _ := json.Marshal(map[string]any{"requestId": "rb_plain", "cwd": plainDir, "branch": "feat/x"})
	srv.handleGitParityOps(context.Background(), plainSink, "checkout.rename_branch.request", plainRaw)
	plainResp := decodeLastSessionPayload(t, plainSink, "checkout.rename_branch.response")
	if plainResp["success"] != false {
		t.Fatalf("expected non-git refusal, got %+v", plainResp)
	}

	// Create an unpublished worktree workspace on a non-default branch.
	wtWS, _, err := srv.createWorktreeWorkspaceWithSetup(
		context.Background(),
		repo,
		workspace.WorktreeIntentInput{
			Action:     "branch-off",
			RefName:    "main",
			BranchName: "feat/old-name",
		},
		nil,
		false,
	)
	if err != nil {
		t.Fatalf("createWorktreeWorkspaceWithSetup: %v", err)
	}

	// Cannot rename onto an occupied branch ("main").
	occupiedSink := &recordingSink{}
	occupiedRaw, _ := json.Marshal(map[string]any{"requestId": "rb_occ", "cwd": wtWS.Cwd, "branch": localWS.DisplayName})
	srv.handleGitParityOps(context.Background(), occupiedSink, "checkout.rename_branch.request", occupiedRaw)
	occupiedResp := decodeLastSessionPayload(t, occupiedSink, "checkout.rename_branch.response")
	if occupiedResp["success"] != false {
		t.Fatalf("expected occupied branch refusal, got %+v", occupiedResp)
	}

	// Renaming local unpublished branch succeeds and updates persisted/descriptor workspace name.
	okSink := &recordingSink{}
	okRaw, _ := json.Marshal(map[string]any{"requestId": "rb_ok", "cwd": wtWS.Cwd, "branch": "feat/new-name"})
	srv.handleGitParityOps(context.Background(), okSink, "checkout.rename_branch.request", okRaw)
	okResp := decodeLastSessionPayload(t, okSink, "checkout.rename_branch.response")
	if okResp["success"] != true || okResp["currentBranch"] != "feat/new-name" {
		t.Fatalf("rename failed: %+v", okResp)
	}
	updatedWS := srv.findWorkspaceRecord(wtWS.WorkspaceID)
	if updatedWS == nil || updatedWS.Branch == nil || *updatedWS.Branch != "feat/new-name" || updatedWS.DisplayName != "feat/new-name" {
		t.Fatalf("workspace record not refreshed: %+v", updatedWS)
	}
	if desc := buildWorkspaceDescriptor(*updatedWS, prj); desc["name"] != "feat/new-name" {
		t.Fatalf("descriptor name = %v, want feat/new-name", desc["name"])
	}

	// Publishing the branch blocks subsequent renames.
	runGitOut(t, wtWS.Cwd, "push", "-q", "-u", "origin", "feat/new-name")
	pushedSink := &recordingSink{}
	pushedRaw, _ := json.Marshal(map[string]any{"requestId": "rb_pushed", "cwd": wtWS.Cwd, "branch": "feat/after-push"})
	srv.handleGitParityOps(context.Background(), pushedSink, "checkout.rename_branch.request", pushedRaw)
	pushedResp := decodeLastSessionPayload(t, pushedSink, "checkout.rename_branch.response")
	if pushedResp["success"] != false {
		t.Fatalf("expected published branch refusal, got %+v", pushedResp)
	}

	// Reset upstream & attach cached PR -> still refused.
	runGitOut(t, wtWS.Cwd, "branch", "--unset-upstream")
	runGitOut(t, wtWS.Cwd, "push", "origin", "--delete", "feat/new-name")
	srv.prStatus = newPRStatusState()
	srv.prStatus.entries[wtWS.Cwd] = &prStatusEntry{
		forge: "github",
		runtime: map[string]any{
			"featuresEnabled": true,
			"pullRequest": map[string]any{
				"number":      99,
				"url":         "https://github.com/acme/repo/pull/99",
				"title":       "Rename blocked PR",
				"state":       "OPEN",
				"baseRefName": "main",
				"headRefName": "feat/new-name",
				"isMerged":    false,
			},
			"error": nil,
		},
	}
	prSink := &recordingSink{}
	prRaw, _ := json.Marshal(map[string]any{"requestId": "rb_pr", "cwd": wtWS.Cwd, "branch": "feat/with-pr"})
	srv.handleGitParityOps(context.Background(), prSink, "checkout.rename_branch.request", prRaw)
	prResp := decodeLastSessionPayload(t, prSink, "checkout.rename_branch.response")
	if prResp["success"] != false {
		t.Fatalf("expected PR branch refusal, got %+v", prResp)
	}

	// Detached HEAD refuses rename.
	delete(srv.prStatus.entries, wtWS.Cwd)
	runGitOut(t, wtWS.Cwd, "checkout", "-q", "--detach")
	detachSink := &recordingSink{}
	detachRaw, _ := json.Marshal(map[string]any{"requestId": "rb_detach", "cwd": wtWS.Cwd, "branch": "feat/from-detach"})
	srv.handleGitParityOps(context.Background(), detachSink, "checkout.rename_branch.request", detachRaw)
	detachResp := decodeLastSessionPayload(t, detachSink, "checkout.rename_branch.response")
	if detachResp["success"] != false {
		t.Fatalf("expected detached HEAD refusal, got %+v", detachResp)
	}
}
