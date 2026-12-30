package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestScopedBranchCreation(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	base := t.TempDir()
	gitInit(t, base)
	ws := createTestWorktreeWorkspace(t, srv, base, nil)
	topic := ws.Cwd
	source := runGitOut(t, base, "symbolic-ref", "HEAD")
	want := runGitOut(t, base, "rev-parse", "HEAD")
	runGitOut(t, topic, "config", "branch.autoSetupMerge", "always")
	runServerGit(t, topic, "commit", "--allow-empty", "-m", "different tip")
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws"
	owner := dialOpenSession(t, ctx, url, "owner")
	writer := dialOpenSession(t, ctx, url, "writer")
	fixture := sessionScopeFixture{ctx: ctx, ownerWS: owner}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "set-scope", "sessionId": fixture.sessionIDForOtherConnection(t),
		"scope": map[string]any{"pathPrefixes": []string{topic}},
	})
	if got := readUntilSessionType(t, ctx, owner, "access.session.set_scope.response", ""); got["updated"] != true {
		t.Fatal(got)
	}
	fixture.scopedWS = writer
	before := runGitOut(t, base, "show-ref")
	expectScopedAccessDenied(t, &fixture, map[string]any{"type": "checkout.switch_branch.request", "requestId": "outside", "cwd": base, "branch": "outside", "create": true, "baseRef": source})
	sendSessionFrame(t, ctx, writer, map[string]any{"type": "checkout.switch_branch.request", "requestId": "gone", "cwd": topic, "branch": "new", "create": true, "baseRef": "refs/heads/gone"})
	if got := readUntilSessionType(t, ctx, writer, "checkout.switch_branch.response", ""); got["success"] != false {
		t.Fatal(got)
	}
	if got := runGitOut(t, base, "show-ref"); got != before || runGitOut(t, base, "symbolic-ref", "HEAD") != source || runGitOut(t, topic, "symbolic-ref", "HEAD") != "refs/heads/happy-fox" {
		t.Fatal("refusal changed a branch")
	}
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "workspace.list.request", "requestId": "observe", "subscribe": map[string]any{}})
	_ = readUntilSessionType(t, ctx, owner, "workspace.list.response", "")
	const name = "fix/#123-login"
	sendSessionFrame(t, ctx, writer, map[string]any{"type": "checkout.switch_branch.request", "requestId": "create", "cwd": topic, "branch": name, "create": true, "baseRef": source})
	if got := readUntilSessionType(t, ctx, writer, "checkout.switch_branch.response", ""); got["success"] != true {
		t.Fatal(got)
	}
	for {
		update := readUntilSessionType(t, ctx, owner, "workspace_update", "")
		descriptor, _ := update["workspace"].(map[string]any)
		if descriptor["id"] == ws.WorkspaceID && descriptor["name"] == name {
			break
		}
	}
	srv.applyGeneratedWorktreeBranch(ctx, ws.WorkspaceID, "happy-fox", "late-name")
	assertLiteralBranch(t, topic, name, source, want)
	if runGitOut(t, base, "symbolic-ref", "HEAD") != source {
		t.Fatal("sibling moved")
	}
}

func assertLiteralBranch(t *testing.T, cwd, name, source, want string) {
	t.Helper()
	if got := runGitOut(t, cwd, "symbolic-ref", "HEAD"); got != "refs/heads/"+name {
		t.Fatal(got)
	}
	for _, ref := range []string{"HEAD", source} {
		if got := runGitOut(t, cwd, "rev-parse", ref); got != want {
			t.Fatalf("%s = %s, want %s", ref, got, want)
		}
	}
	if got := runGitOut(t, cwd, "for-each-ref", "--format=%(upstream)", "refs/heads/"+name); got != "" {
		t.Fatal(got)
	}
}

func TestWorkspaceBranchOffLiteral(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	want := runGitOut(t, repo, "rev-parse", "HEAD")
	runGitOut(t, repo, "config", "branch.autoSetupMerge", "always")
	runGitOut(t, repo, "branch", "来源")
	runGitOut(t, repo, "commit", "--allow-empty", "-m", "different tip")
	runGitOut(t, repo, "tag", "来源")
	const source = "refs/heads/来源"
	const name = "功能/修复"
	ws := createTestWorktreeWorkspace(t, srv, repo, map[string]any{"branchName": name, "refName": source, "worktreeSlug": "safe-name"})
	if filepath.Base(ws.Cwd) != "safe-name" || ws.BranchAutoNameEligible {
		t.Fatal("wrong directory or auto-name eligibility")
	}
	assertLiteralBranch(t, ws.Cwd, name, source, want)
	if meta := workspace.ReadWorktreeMetadata(ws.Cwd); meta == nil || meta.BaseRef != source {
		t.Fatalf("wrong source: %+v", meta)
	}
}

func TestRevokedBranchSwitch(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	runGitOut(t, repo, "branch", "free")
	sink := &recordingSink{}
	srv.SetSinkPermissions(sink, []string{"workspace.read", "workspace.write"})
	ctx := withRequestSessionContext(t.Context(), srv.sessionContextForSink(sink))
	srv.SetSinkPermissions(sink, []string{"workspace.read"})
	before := runGitOut(t, repo, "symbolic-ref", "HEAD")
	snapshot := func() string {
		var state strings.Builder
		for _, path := range []string{".git/HEAD", ".git/index", "f.txt"} {
			data, err := os.ReadFile(filepath.Join(repo, path))
			if err != nil {
				t.Fatal(err)
			}
			state.Write(data)
		}
		state.WriteString(runGitOut(t, repo, "show-ref"))
		return state.String()
	}
	initial := snapshot()
	raw, _ := json.Marshal(map[string]any{"cwd": repo, "branch": "free", "requestId": "revoked", "type": "checkout.switch_branch.request"})
	srv.handleGitParityOps(ctx, sink, "checkout.switch_branch.request", raw)
	if snapshot() != initial || runGitOut(t, repo, "symbolic-ref", "HEAD") != before {
		t.Fatal("revoked switch changed checkout")
	}
	if got := decodeLastSessionPayload(t, sink, "checkout.switch_branch.response"); got["success"] != false {
		t.Fatal(got)
	}
}
