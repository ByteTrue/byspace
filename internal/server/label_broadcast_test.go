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

	"github.com/coder/websocket"
)

func TestLabelSubscriptionRejectsDamagedCatalog(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	_, ws, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn := dialOpenSession(t, ctx, directHelloGateURL(t, srv), "label-reader")
	path := filepath.Join(home, "projects", "labels.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	list := map[string]any{"type": "workspace.label.list.request", "requestId": "list", "subscribe": map[string]any{"subscriptionId": "list_sub"}}
	assign := map[string]any{"type": "workspace.label.assignment.set.request", "requestId": "assign", "workspaceId": ws.WorkspaceID, "assigned": true, "label": map[string]any{"name": "A", "color": "red"}}
	for _, req := range []map[string]any{list, assign} {
		sendSessionFrame(t, ctx, conn, req)
		kind, payload := readSessionResponseForTestRequest(t, ctx, conn, req["requestId"].(string))
		if kind != "rpc_error" || payload["code"] != "workspace_label_storage_uncertain" {
			t.Fatalf("%s: %+v", kind, payload)
		}
	}
	if err := os.WriteFile(path, []byte(`{"generation":"g","headSeq":23,"labels":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	sendSessionFrame(t, ctx, conn, list)
	snapshot := readUntilSessionType(t, ctx, conn, "workspace.label.list.response", "")
	if snapshot["sync"].(map[string]any)["headSeq"] != float64(23) {
		t.Fatal(snapshot)
	}
	sendSessionFrame(t, ctx, conn, assign)
	frame := readUntilSessionType(t, ctx, conn, "workspace.label.update", "")
	if frame["generation"] != "g" || frame["seq"] != float64(24) {
		t.Fatal(frame)
	}
}

// A label rename or delete rewrites the label on every workspace that carries it. Node published
// each rewritten workspace; the Go port only advanced the catalog, so every client kept the stale
// chip (and then lost it, once the catalog frame dropped the old name) until it reloaded.
func TestLabelRenameAndDeleteBroadcastTheWorkspaces(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "0.20.2-test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	_, workspace, err := srv.store.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"cli_labels","clientType":"browser","protocolVersion":1}`))
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")

	send := func(message map[string]any) {
		t.Helper()
		frame, _ := json.Marshal(map[string]any{"type": "session", "message": message})
		if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatal(err)
		}
	}
	send(map[string]any{
		"type": "fetch_workspaces_request", "requestId": "label_workspace_subscribe",
		"subscribe": map[string]any{},
	})
	_ = readUntilSessionType(t, ctx, ws, "fetch_workspaces_response", "")
	labelsInUpdate := func() []string {
		t.Helper()
		update := readUntilSessionType(t, ctx, ws, "workspace_update", "")
		descriptor, _ := update["workspace"].(map[string]any)
		if descriptor["id"] != workspace.WorkspaceID {
			t.Fatalf("update for another workspace: %+v", update)
		}
		var labels []string
		raw, _ := descriptor["labels"].([]any)
		for _, label := range raw {
			labels = append(labels, label.(string))
		}
		return labels
	}

	for _, name := range []string{"Urgent", "Frontend"} {
		send(map[string]any{
			"type":        "workspace.label.assignment.set.request",
			"requestId":   "assign_" + name,
			"workspaceId": workspace.WorkspaceID,
			"label":       map[string]any{"name": name, "color": "red"},
			"assigned":    true,
		})
		_ = labelsInUpdate()
		_ = readUntilSessionType(t, ctx, ws, "workspace.label.assignment.set.response", "")
	}

	send(map[string]any{"type": "workspace.label.update.request", "requestId": "rename", "name": "urgent", "newName": "Blocked"})
	if labels := labelsInUpdate(); !slices.Equal(labels, []string{"Blocked", "Frontend"}) {
		t.Fatalf("rename broadcast %v", labels)
	}
	renamed := readUntilSessionType(t, ctx, ws, "workspace.label.update.response", "")
	if renamed["affectedWorkspaceCount"] != float64(1) {
		t.Fatalf("rename response %+v", renamed)
	}

	// Renaming onto another label is refused with the code the client shows a message for.
	send(map[string]any{"type": "workspace.label.update.request", "requestId": "collide", "name": "Blocked", "newName": "frontend"})
	refused := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if refused["requestId"] != "collide" || refused["code"] != "label_name_taken" {
		t.Fatalf("collision should be refused with label_name_taken: %+v", refused)
	}

	send(map[string]any{"type": "workspace.label.delete.request", "requestId": "delete", "name": "BLOCKED"})
	if labels := labelsInUpdate(); !slices.Equal(labels, []string{"Frontend"}) {
		t.Fatalf("delete broadcast %v", labels)
	}
	deleted := readUntilSessionType(t, ctx, ws, "workspace.label.delete.response", "")
	if deleted["affectedWorkspaceCount"] != float64(1) {
		t.Fatalf("delete response %+v", deleted)
	}
}
