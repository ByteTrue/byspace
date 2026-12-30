package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/home"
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
