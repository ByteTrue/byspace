package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/naming"
)

func TestWorktreeWithoutFirstAgentDoesNotAnnounceRunning(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)
	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "worktree-no-first-agent")
	payload := sendCreateBySpaceWorktreeRequestOverWS(t, ctx, ws, map[string]any{
		"requestId": "no_agent", "cwd": repo, "worktreeSlug": "no-agent", "action": "branch-off",
	})
	desc, ok := payload["workspace"].(map[string]any)
	if !ok || payload["error"] != nil || payload["requestId"] != "no_agent" || desc["status"] != bucketDone {
		t.Fatalf("worktree with no initial agent should be done: %+v", payload)
	}
}

func TestWorktreeFirstAgentAttachmentsSeedBranchNaming(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	generator := &fakeNamingGenerator{fn: func(context.Context, string) (naming.Result, error) {
		return naming.Result{Branch: "fix/checkout"}, nil
	}}
	srv.namingGenerator = generator
	repo := t.TempDir()
	gitInit(t, repo)
	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "worktree-first-agent")
	payload := sendCreateBySpaceWorktreeRequestOverWS(t, ctx, ws, map[string]any{
		"requestId": "first_agent", "cwd": repo, "worktreeSlug": "first-agent", "action": "branch-off",
		"firstAgentContext": map[string]any{"attachments": []any{
			map[string]any{"type": "forge_change_request", "mimeType": "application/byspace-forge-change-request", "number": 7, "title": "Fix checkout", "url": "https://example.test/pr/7"},
		}},
	})
	desc, ok := payload["workspace"].(map[string]any)
	if !ok || payload["error"] != nil || payload["requestId"] != "first_agent" || desc["status"] != bucketRunning {
		t.Fatalf("worktree awaiting first agent should be running: %+v", payload)
	}
	srv.autoNameWg.Wait()
	want := "<attachments>\nGitHub PR #7: Fix checkout\nhttps://example.test/pr/7\n</attachments>"
	if !slices.Equal(generator.calls, []string{want}) {
		t.Fatalf("attachment-only naming inputs = %q, want one call with %q", generator.calls, want)
	}
	id, _ := desc["id"].(string)
	record := srv.findWorkspaceRecord(id)
	if record == nil || record.Branch == nil || *record.Branch != "fix/checkout" {
		t.Fatalf("generated branch not saved: %+v", record)
	}
	if got := gitTestCmd(t, record.Cwd, "rev-parse", "--abbrev-ref", "HEAD"); got != "fix/checkout" {
		t.Fatalf("branch = %q, want fix/checkout", got)
	}
}

func TestWorkspaceFirstAgentSharesAttachmentNamingWithCreateAgent(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newFactoryTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)
	ready, release := make(chan struct{}), make(chan struct{})
	started := sync.OnceFunc(func() { close(ready) })
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	generator := &fakeNamingGenerator{fn: func(ctx context.Context, _ string) (naming.Result, error) {
		started()
		select {
		case <-ctx.Done():
			return naming.Result{}, ctx.Err()
		case <-release:
			return naming.Result{Title: "Checkout race", Branch: "fix/checkout-race"}, nil
		}
	}}
	srv.namingGenerator = generator
	ws := createTestWorktreeWorkspace(t, srv, repo, map[string]any{
		"firstAgentContext": map[string]any{
			"prompt": " Inspect failures ",
			"attachments": []any{
				map[string]any{"type": "text", "mimeType": "text/plain", "text": "checkout race"},
				map[string]any{"type": "text", "mimeType": "text/plain", "contextKind": "chat_history", "text": "unrelated fork transcript"},
			},
		},
	})
	select {
	case <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("workspace naming did not start")
	}
	agent := createTestAgent(t, srv, map[string]any{
		"requestId": "first_agent_title", "workspaceId": ws.WorkspaceID, "initialPrompt": "Inspect failures",
		"config": map[string]any{"provider": "mock", "model": "ten-second-stream"},
	})
	finish()
	srv.autoNameWg.Wait()
	want := "<user-prompt>\nInspect failures\n</user-prompt>\n\n<attachments>\ncheckout race\n</attachments>"
	if !slices.Equal(generator.calls, []string{want}) {
		t.Fatalf("shared naming inputs = %q, want one call with %q", generator.calls, want)
	}
	updated, err := srv.store.GetAgent(agent.ID)
	if err != nil || updated == nil || updated.Title == nil || *updated.Title != "Checkout race" || !updated.AutoTitleApplied {
		t.Fatalf("first agent title = %+v, err = %v", updated, err)
	}
}

func TestDirectoryCreateDoesNotEchoTheInitialPrompt(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "directory-first-agent")
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "workspace.create.request", "requestId": "first_agent",
		"source":            map[string]any{"kind": "directory", "path": t.TempDir()},
		"firstAgentContext": map[string]any{"prompt": "Private draft"},
	})
	payload := readUntilSessionType(t, ctx, ws, "workspace.create.response", "")
	desc, ok := payload["workspace"].(map[string]any)
	if !ok || desc["status"] != bucketRunning || payload["error"] != nil || payload["requestId"] != "first_agent" {
		t.Fatalf("expected a directory awaiting its initial agent, got %+v", payload)
	}
	if _, echoed := payload["firstAgentContext"]; echoed {
		t.Fatal("workspace.create.response echoed the initial prompt")
	}
}

func TestWorktreeRejectsMalformedFirstAgentAttachmentsBeforeCreatingResources(t *testing.T) {
	for _, operation := range []string{"workspace.worktree.create.request", "workspace.create.request"} {
		t.Run(operation, func(t *testing.T) {
			srv := newFactoryTestServer(t, t.TempDir())
			repo := t.TempDir()
			gitInit(t, repo)
			ctx, url := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, url, "invalid-attachments")
			request := map[string]any{
				"type": operation, "requestId": "bad_attachments",
				"firstAgentContext": map[string]any{"attachments": "not-an-array"},
			}
			responseType := "workspace.worktree.create.response"
			if operation == "workspace.create.request" {
				request["source"] = map[string]any{"kind": "worktree", "cwd": repo, "worktreeSlug": "bad-context"}
				responseType = "workspace.create.response"
			} else {
				request["cwd"] = repo
				request["worktreeSlug"] = "bad-context"
			}
			sendSessionFrame(t, ctx, ws, request)
			payload := readUntilSessionType(t, ctx, ws, responseType, "")
			if payload["requestId"] != "bad_attachments" || payload["errorCode"] != "invalid_request" || payload["workspace"] != nil || payload["error"] != "Invalid firstAgentContext" {
				t.Fatalf("expected correlated firstAgentContext rejection, got %+v", payload)
			}
			if projects, err := srv.store.ListProjects(); err != nil || len(projects) != 0 {
				t.Fatalf("unexpected projects: %+v, err = %v", projects, err)
			}
			if workspaces, err := srv.store.ListWorkspaces(); err != nil || len(workspaces) != 0 {
				t.Fatalf("unexpected workspaces: %+v, err = %v", workspaces, err)
			}
			if _, err := os.Stat(filepath.Join(srv.homeDir, "worktrees")); !os.IsNotExist(err) {
				t.Fatalf("worktree path should not exist: %v", err)
			}
		})
	}
}
