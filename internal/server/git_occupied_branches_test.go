package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

func runServerGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := proc.Command("git", args...)
	cmd.Dir = dir
	setTestGitIdentity(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func decodeLastSessionPayload(t *testing.T, sink *recordingSink, msgType string) map[string]any {
	t.Helper()
	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	for i := len(texts) - 1; i >= 0; i-- {
		var env struct {
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(texts[i]), &env); err == nil && env.Message.Type == msgType {
			return env.Message.Payload
		}
	}
	t.Fatalf("no %s message found", msgType)
	return nil
}

func TestBranchSuggestionsOccupiedBranchesAndSwitchStderr(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newTestServer(t, filepath.Join(t.TempDir(), "home"))
	repo := t.TempDir()
	runServerGit(t, repo, "init", "-b", "main")
	runServerGit(t, repo, "config", "user.email", "test@example.com")
	runServerGit(t, repo, "config", "user.name", "Test User")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runServerGit(t, repo, "add", "README.md")
	runServerGit(t, repo, "commit", "-m", "init")
	runServerGit(t, repo, "branch", "free-branch", "main")

	addRaw, _ := json.Marshal(map[string]any{"requestId": "add_1", "cwd": repo})
	srv.handleProjectAdd(context.Background(), &recordingSink{}, addRaw)

	// Even with 0 workspaces, main checkout's on-disk branch is reported as occupied.
	suggestSink0 := &recordingSink{}
	suggestRaw0, _ := json.Marshal(map[string]any{"requestId": "s0", "cwd": repo, "limit": 50})
	srv.handleGitParityOps(context.Background(), suggestSink0, "checkout.suggest_branches.request", suggestRaw0)
	payload0 := decodeLastSessionPayload(t, suggestSink0, "checkout.suggest_branches.response")
	occ0, _ := payload0["occupiedBranches"].([]any)
	var occList0 []string
	for _, item := range occ0 {
		if s, ok := item.(string); ok {
			occList0 = append(occList0, s)
		}
	}
	if !slices.Contains(occList0, "main") {
		t.Fatalf("expected main in occupiedBranches with 0 workspaces, got %v", occList0)
	}

	projects, err := srv.store.ListProjects()
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects = %+v, err = %v", projects, err)
	}

	wtSink := &recordingSink{}
	wtRaw, _ := json.Marshal(map[string]any{
		"requestId": "wt_1",
		"source": map[string]any{
			"kind":         "worktree",
			"cwd":          repo,
			"projectId":    projects[0].ProjectID,
			"worktreeSlug": "feat-occupied",
			"action":       "branch-off",
		},
	})
	srv.handleWorkspaceCreate(context.Background(), wtSink, wtRaw)
	wtPayload := decodeLastWorkspaceCreatePayload(t, wtSink)
	wsObj, ok := wtPayload["workspace"].(map[string]any)
	if !ok {
		t.Fatalf("expected created worktree workspace, got %+v", wtPayload)
	}
	wtDir, _ := wsObj["workspaceDirectory"].(string)

	suggestSink := &recordingSink{}
	suggestRaw, _ := json.Marshal(map[string]any{"requestId": "s1", "cwd": wtDir, "limit": 50})
	srv.handleGitParityOps(context.Background(), suggestSink, "checkout.suggest_branches.request", suggestRaw)
	payload := decodeLastSessionPayload(t, suggestSink, "checkout.suggest_branches.response")
	occRaw, _ := payload["occupiedBranches"].([]any)
	var occList []string
	for _, item := range occRaw {
		if s, ok := item.(string); ok {
			occList = append(occList, s)
		}
	}
	if !slices.Contains(occList, "main") || !slices.Contains(occList, "feat-occupied") {
		t.Fatalf("occupiedBranches = %v, want main and feat-occupied", occList)
	}
	if slices.Contains(occList, "free-branch") {
		t.Fatalf("free-branch should not be marked occupied: %v", occList)
	}

	// Attempting to switch worktree onto main must surface git stderr and NOT_ALLOWED code.
	switchSink := &recordingSink{}
	switchRaw, _ := json.Marshal(map[string]any{
		"requestId": "sw_1",
		"cwd":       wtDir,
		"branch":    "main",
		"create":    false,
	})
	srv.handleGitParityOps(context.Background(), switchSink, "checkout.switch_branch.request", switchRaw)
	switchPayload := decodeLastSessionPayload(t, switchSink, "checkout.switch_branch.response")
	if okVal, _ := switchPayload["success"].(bool); okVal {
		t.Fatalf("expected switch onto occupied main to fail, got %+v", switchPayload)
	}
	errObj, _ := switchPayload["error"].(map[string]any)
	code, _ := errObj["code"].(string)
	msg, _ := errObj["message"].(string)
	if code != CheckoutErrNotAllowed {
		t.Fatalf("error.code = %q, want %q (msg=%q)", code, CheckoutErrNotAllowed, msg)
	}
	if !strings.Contains(strings.ToLower(msg), "worktree") && !strings.Contains(strings.ToLower(msg), "checked out") {
		t.Fatalf("error.message = %q, want git stderr explaining branch is already checked out", msg)
	}
}
