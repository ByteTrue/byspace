package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func patchMetadata(t *testing.T, ctx context.Context, client *websocket.Conn, id, target string, patch map[string]any) {
	t.Helper()
	sendSessionFrame(t, ctx, client, map[string]any{
		"type": "workspace.metadata.patch.request", "requestId": id, "workspaceId": target, "patch": patch,
	})
	reply := readSessionResponseForRequest(t, ctx, client, "workspace.metadata.patch.response", id)
	if reply["workspaceId"] != target || reply["error"] != nil || reply["metadata"] == nil {
		t.Fatalf("%s failed: %+v", id, reply)
	}
}

func rejectMetadataPatch(t *testing.T, ctx context.Context, client *websocket.Conn, id, target string, patch any) {
	t.Helper()
	sendSessionFrame(t, ctx, client, map[string]any{
		"type": "workspace.metadata.patch.request", "requestId": id, "workspaceId": target, "patch": patch,
	})
	kind, reply := readSessionResponseForTestRequest(t, ctx, client, id)
	if kind != "workspace.metadata.patch.response" && kind != "rpc_error" {
		t.Fatalf("unexpected refusal %s: %+v", kind, reply)
	}
	if message, _ := reply["error"].(string); message == "" || reply["metadata"] != nil {
		t.Fatalf("%s should refuse without metadata: %+v", id, reply)
	}
}

func TestWorkspaceMetadataScopedTarget(t *testing.T) {
	f := newSessionScopeFixture(t)
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "workspace.metadata.patch.request", "requestId": "alternate-target",
		"workspaceId": f.workspaceA.WorkspaceID, "workspaceID": f.workspaceB.WorkspaceID,
		"patch": map[string]any{"denied": true},
	})
	if got := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "rpc_error", "alternate-target"); got["code"] != "invalid_request" {
		t.Fatalf("expected ambiguous target rejection: %+v", got)
	}
}

func TestWorkspaceMetadataRefusal(t *testing.T) {
	srv, ctx, url := openAuthorizationTestServer(t)
	_, ws, err := srv.store.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := dialOpenSession(t, ctx, url, "owner")
	reader := dialSessionWithPermissions(t, ctx, url, "reader", []string{"workspace.read", "workspace.write"})
	observer := dialOpenSession(t, ctx, url, "observer")
	fetchWorkspacesWithSubscription(t, ctx, observer, "before", map[string]any{}, nil, "workspace.list.response")
	patch := map[string]any{"forbidden": true}
	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "workspace.metadata.patch.request", "workspaceId": ws.WorkspaceID, "requestId": "read-only", "patch": patch,
	})
	denial := readSessionResponseForRequest(t, ctx, reader, "rpc_error", "read-only")
	if denial["code"] != "access_denied" || denial["metadata"] != nil {
		t.Fatalf("reader: %+v", denial)
	}
	rejectMetadataPatch(t, ctx, owner, "blank", "", patch)
	rejectMetadataPatch(t, ctx, owner, "padded", " "+ws.WorkspaceID, patch)
	rejectMetadataPatch(t, ctx, owner, "cwd", ws.Cwd, patch)
	rejectMetadataPatch(t, ctx, owner, "unknown", "missing", patch)
	rejectMetadataPatch(t, ctx, owner, "null", ws.WorkspaceID, nil)
	rejectMetadataPatch(t, ctx, owner, "array", ws.WorkspaceID, []any{"title"})
	srv.store.SetAtomicWriter(func(name string, data []byte, mode os.FileMode) error {
		if filepath.Base(name) == filepath.Base(home.WorkspacesFile) {
			return errors.New("disk full")
		}
		return home.WriteAtomic(name, data, mode)
	})
	rejectMetadataPatch(t, ctx, owner, "write", ws.WorkspaceID, patch)
	sendSessionFrame(t, ctx, observer, map[string]any{"type": "workspace.list.request", "requestId": "barrier"})
	seen := readSessionTypesUntilResponse(t, ctx, observer, "workspace.list.response", "barrier")
	if slices.Contains(seen, "workspace_update") {
		t.Fatalf("published refused patch: %v", seen)
	}
	after := fetchWorkspacesWithSubscription(t, ctx, observer, "after", nil, nil, "workspace.list.response")
	metadata, ok := findWorkspaceEntry(t, after, ws.WorkspaceID)["metadata"].(map[string]any)
	if !ok || len(metadata) != 0 {
		t.Fatalf("refused patch changed metadata: %+v", after)
	}
}

// Capture the grant used by dispatch, then change scope and restore it before
// the handler commits. The replacement grant must not revive the old request.
func replacedWorkspaceGrant(t *testing.T, srv *Server, sink frameSink) context.Context {
	t.Helper()
	session := newAdmittedSessionContext(newPrincipal("user", "", "", "", "", []string{"workspace.read", "workspace.write", "workspace.manage"}, nil))
	if !srv.connectionRegistry.register(sink, session) {
		t.Fatal("register")
	}
	ctx := withRequestSessionContext(t.Context(), srv.sessionContextForSink(sink))
	srv.connectionRegistry.updatePrincipal(sink, func(p Principal) Principal { return p.withScope(&sessionAccessScope{WorkspaceIDs: []string{"other"}}) })
	srv.connectionRegistry.update(sink, session)
	return ctx
}

func TestWorkspaceMetadataReplacedGrant(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	_, ws, err := srv.store.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	ctx := replacedWorkspaceGrant(t, srv, sink)
	raw, _ := json.Marshal(map[string]any{"type": "workspace.metadata.patch.request", "requestId": "old", "workspaceId": ws.WorkspaceID, "patch": map[string]any{"private": true}})
	srv.handleWorkspaceMetadataPatch(ctx, sink, "old", raw)
	if got := srv.findWorkspaceRecord(ws.WorkspaceID); len(got.Metadata) != 0 {
		t.Fatalf("revoked patch persisted: %v", got.Metadata)
	}
	if got := decodeLastSessionPayload(t, sink, "rpc_error"); got["code"] != "access_denied" || got["metadata"] != nil {
		t.Fatal(got)
	}
}

func TestCheckoutReplacedGrant(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := t.TempDir()
	gitInit(t, dir)
	ws := createTestWorktreeWorkspace(t, srv, dir, nil)
	runGitOut(t, dir, "branch", "candidate")
	sink := &recordingSink{}
	ctx := replacedWorkspaceGrant(t, srv, sink)
	t.Run("switch", func(t *testing.T) {
		before := runGitOut(t, dir, "symbolic-ref", "HEAD")
		raw, _ := json.Marshal(map[string]any{"type": "checkout.switch_branch.request", "requestId": "switch", "branch": "candidate", "cwd": dir})
		srv.handleGitParityOps(ctx, sink, "checkout.switch_branch.request", raw)
		if runGitOut(t, dir, "symbolic-ref", "HEAD") != before {
			t.Fatal("revoked request switched branch")
		}
	})
	t.Run("comparison", func(t *testing.T) {
		path := workspace.WorktreeMetadataPath(ws.Cwd)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(map[string]any{"type": "workspace.base.set.request", "requestId": "base", "workspaceId": ws.WorkspaceID, "baseRef": "refs/heads/candidate"})
		srv.handleWorkspaceBase(ctx, sink, "workspace.base.set.request", raw)
		if after, err := os.ReadFile(path); err != nil || string(after) != string(before) {
			t.Fatal("revoked request changed comparison")
		}
	})
}
