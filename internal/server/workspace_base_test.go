package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestWorkspaceComparisonBase(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	repo := t.TempDir()
	gitInit(t, repo)
	ws := createTestWorktreeWorkspace(t, srv, repo, nil)
	sibling := createTestWorktreeWorkspace(t, srv, repo, map[string]any{"worktreeSlug": "other-tree"})
	cwd := ws.Cwd
	const name = "修正/#42"
	const ref = "refs/remotes/other/" + name
	runGitOut(t, repo, "update-ref", ref, "HEAD")
	if err := os.WriteFile(filepath.Join(cwd, "feature.txt"), []byte("added"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, cwd, "add", "feature.txt")
	runGitOut(t, cwd, "commit", "-m", "feature")
	runGitOut(t, cwd, "branch", name)
	runGitOut(t, cwd, "update-ref", "refs/remotes/origin/"+name, "HEAD")
	if err := os.WriteFile(filepath.Join(cwd, "feature.txt"), []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, cwd, "config", "branch.happy-fox.remote", "origin")
	runGitOut(t, cwd, "config", "branch.happy-fox.merge", "refs/heads/"+name)
	if err := os.WriteFile(filepath.Join(cwd, "staged"), []byte("staged"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitOut(t, cwd, "add", "staged")
	if err := os.WriteFile(filepath.Join(cwd, "untracked"), []byte("untracked"), 0600); err != nil {
		t.Fatal(err)
	}
	dir, common, err := workspace.ResolveGitDirs(t.Context(), cwd)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func() []string {
		state := []string{runGitOut(t, cwd, "show-ref")}
		for _, path := range []string{filepath.Join(dir, "HEAD"), filepath.Join(dir, "index"), filepath.Join(common, "config"), filepath.Join(cwd, "feature.txt"), filepath.Join(cwd, "staged"), filepath.Join(cwd, "untracked"), workspace.WorktreeMetadataPath(sibling.Cwd)} {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			state = append(state, string(data))
		}
		return state
	}
	before := snapshot()
	server := httptest.NewServer(srv)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	observer := dialOpenSession(t, ctx, url, "observer")
	client := dialOpenSession(t, ctx, url, "client")
	fixture := sessionScopeFixture{ctx: ctx, ownerWS: observer, scopedWS: client}
	sendSessionFrame(t, ctx, observer, map[string]any{"type": "access.session.set_scope.request", "requestId": "set-scope", "sessionId": fixture.sessionIDForOtherConnection(t), "scope": map[string]any{"workspaceIds": []string{ws.WorkspaceID}, "pathPrefixes": []string{cwd}}})
	if got := readUntilSessionType(t, ctx, observer, "access.session.set_scope.response", ""); got["updated"] != true {
		t.Fatal(got)
	}
	expectScopedAccessDenied(t, &fixture, map[string]any{"type": "workspace.base.set.request", "workspaceId": sibling.WorkspaceID, "baseRef": ref, "requestId": "outside"})
	sendSessionFrame(t, ctx, client, map[string]any{"type": "workspace.base.set.request", "workspaceId": ws.WorkspaceID, "baseRef": ref, "requestId": "set"})
	if got := readUntilSessionType(t, ctx, client, "workspace.base.set.response", ""); got["error"] != nil || got["baseRef"] != ref {
		t.Fatal(got)
	}
	for {
		got := readUntilSessionType(t, ctx, observer, "checkout_status_update", "")
		if got["cwd"] == cwd && got["baseRef"] == ref {
			break
		}
	}
	if !slices.Equal(before, snapshot()) {
		t.Fatal("comparison changed Git or sibling state")
	}
	server.Close()
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newIsolatedTestServer(t, home)
	sink := &recordingSink{}
	raw, _ := json.Marshal(map[string]any{"type": "workspace.base.get.request", "requestId": "reopen", "workspaceId": ws.WorkspaceID, "includeRefs": true})
	reopened.handleWorkspaceBase(ctx, sink, "workspace.base.get.request", raw)
	got := decodeLastSessionPayload(t, sink, "workspace.base.get.response")
	if got["error"] != nil || got["baseRef"] != ref || got["baseRefName"] != name {
		t.Fatal(got)
	}
	for _, want := range []string{"refs/heads/" + name, "refs/remotes/origin/" + name, ref} {
		if !slices.Contains(got["refs"].([]any), any(want)) {
			t.Fatal(got)
		}
	}
	files, err := workspace.GetBaseDiff(ctx, cwd, "", false)
	if err != nil || len(files) != 1 || files[0].Path != "feature.txt" || files[0].Additions != 1 {
		t.Fatal(files, err)
	}
}

func TestWorkspaceComparisonBaseDenials(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	repo := t.TempDir()
	gitInit(t, repo)
	ws := createTestWorktreeWorkspace(t, srv, repo, nil)
	runGitOut(t, repo, "branch", "candidate")
	sink := &recordingSink{}
	srv.SetSinkPermissions(sink, []string{"workspace.read", "workspace.write"})
	ctx := withRequestSessionContext(t.Context(), srv.sessionContextForSink(sink))
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	path := workspace.WorktreeMetadataPath(ws.Cwd)
	before := read(path)
	refuse := func(id, cwd string) {
		t.Helper()
		msg := map[string]any{"type": "workspace.base.set.request", "requestId": "deny", "workspaceId": id, "baseRef": "refs/heads/candidate"}
		if cwd != "" {
			msg["cwd"] = cwd
		}
		raw, _ := json.Marshal(msg)
		srv.handleWorkspaceBase(ctx, sink, "workspace.base.set.request", raw)
		if got := decodeLastSessionPayload(t, sink, "workspace.base.set.response"); got["error"] == nil || got["baseRef"] != nil || read(path) != before {
			t.Fatal(got)
		}
	}
	refuse("missing", "")
	refuse(ws.WorkspaceID, repo)
	srv.SetSinkPermissions(sink, []string{"workspace.read"})
	refuse(ws.WorkspaceID, "")
	srv.SetSinkPermissions(sink, []string{"workspace.read", "workspace.write"})
	if err := workspace.WithCheckoutMutation(ctx, repo, func() error { refuse(ws.WorkspaceID, ""); return nil }); err != nil {
		t.Fatal(err)
	}
	_, ordinary, err := srv.ensureWorkspaceForCwd(repo)
	if err != nil {
		t.Fatal(err)
	}
	refuse(ordinary.WorkspaceID, "")
	entry := filepath.Join(ws.Cwd, ".git")
	original := read(entry)
	other := createTestWorktreeWorkspace(t, srv, repo, map[string]any{"worktreeSlug": "other-tree"})
	otherPath := workspace.WorktreeMetadataPath(other.Cwd)
	unchanged := read(otherPath)
	if err := os.WriteFile(entry, []byte(read(filepath.Join(other.Cwd, ".git"))), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(ws.WorkspaceID, "")
	if read(otherPath) != unchanged {
		t.Fatal("redirected write")
	}
	if err := os.WriteFile(entry, []byte("not git"), 0600); err != nil {
		t.Fatal(err)
	}
	refuse(ws.WorkspaceID, "")
	if err := os.WriteFile(entry, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "external")
	if err := os.Symlink(ws.Cwd, alias); err == nil {
		record := ws
		record.Cwd, record.WorktreeRoot = alias, &alias
		if err := srv.store.UpsertWorkspace(record); err != nil {
			t.Fatal(err)
		}
		refuse(ws.WorkspaceID, "")
		if err := srv.store.UpsertWorkspace(ws); err != nil {
			t.Fatal(err)
		}
	}
	shared, err := srv.store.CreateScheduledLocalWorkspace(ws.Cwd, "same-checkout")
	if err != nil {
		t.Fatal(err)
	}
	refuse(shared.WorkspaceID, "")
	if _, err := srv.store.ArchiveWorkspace(ws.WorkspaceID, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	refuse(ws.WorkspaceID, "")
}
