package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
)

func openSubscriptionTestServer(t *testing.T) (*Server, context.Context, string) {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	return srv, ctx, wsURL
}

func assertAbsentSessionTypes(t *testing.T, seen []string, blocked ...string) {
	t.Helper()
	blockedSet := make(map[string]bool, len(blocked))
	for _, msgType := range blocked {
		blockedSet[msgType] = true
	}
	for _, msgType := range seen {
		if blockedSet[msgType] {
			t.Fatalf("unexpected %s frame before pong: %v", msgType, seen)
		}
	}
}

func sessionSyncCursor(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	syncPayload, ok := response["sync"].(map[string]any)
	if !ok {
		t.Fatalf("response has no sync block: %+v", response)
	}
	generation, _ := syncPayload["generation"].(string)
	headSeq, ok := syncPayload["headSeq"].(float64)
	if generation == "" || !ok {
		t.Fatalf("response sync block is incomplete: %+v", syncPayload)
	}
	return map[string]any{"generation": generation, "afterSeq": headSeq}
}

func fetchAgentsWithSubscription(t *testing.T, ctx context.Context, ws *websocket.Conn, requestID string, subscribe any, sync ...map[string]any) map[string]any {
	t.Helper()
	message := map[string]any{
		"type":      "agent.list.request",
		"requestId": requestID,
		"scope":     "active",
	}
	if subscribe != nil {
		message["subscribe"] = subscribe
	}
	if len(sync) > 0 && sync[0] != nil {
		message["sync"] = sync[0]
	}
	sendSessionFrame(t, ctx, ws, message)
	kind, payload := readSessionResponseForTestRequest(t, ctx, ws, requestID)
	if kind != "agent.list.response" {
		t.Fatalf("fetch_agents response type = %s, want agent.list.response: %+v", kind, payload)
	}
	return payload
}

func fetchWorkspacesWithSubscription(t *testing.T, ctx context.Context, ws *websocket.Conn, requestID string, subscribe any, sync map[string]any, wantType string) map[string]any {
	t.Helper()
	message := map[string]any{
		"type":      "workspace.list.request",
		"requestId": requestID,
	}
	if subscribe != nil {
		message["subscribe"] = subscribe
	}
	if sync != nil {
		message["sync"] = sync
	}
	sendSessionFrame(t, ctx, ws, message)
	kind, payload := readSessionResponseForTestRequest(t, ctx, ws, requestID)
	if kind != wantType {
		t.Fatalf("fetch_workspaces response type = %s, want %s: %+v", kind, wantType, payload)
	}
	return payload
}

func workspaceResponseContains(response map[string]any, workspaceID string) bool {
	entries, _ := response["entries"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		if entry["id"] == workspaceID {
			return true
		}
	}
	return false
}

func agentResponseContains(response map[string]any, agentID string) bool {
	entries, _ := response["entries"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		agent, _ := entry["agent"].(map[string]any)
		if agent["id"] == agentID {
			return true
		}
	}
	return false
}

func TestDirectoryUpdatesReachOnlySubscribedSessionsAndRestoreOnReconnect(t *testing.T) {
	srv, ctx, wsURL := openSubscriptionTestServer(t)
	dir := t.TempDir()
	project, workspace, err := srv.Store().CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agent := store.AgentRecord{
		ID:             "agent-subscription-1",
		Provider:       "pi",
		Cwd:            dir,
		WorkspaceID:    workspace.WorkspaceID,
		Title:          strPtr("Initial agent"),
		CreatedAt:      now,
		UpdatedAt:      now,
		LastActivityAt: now,
		LastStatus:     "idle",
		Labels:         map[string]string{},
	}
	if err := srv.Store().UpsertAgent(agent); err != nil {
		t.Fatal(err)
	}

	owner := dialOpenSession(t, ctx, wsURL, "directory-owner")
	unsubscribed := dialOpenSession(t, ctx, wsURL, "directory-unsubscribed")
	agentSubscriber := dialOpenSession(t, ctx, wsURL, "directory-agent-subscriber")
	workspaceSubscriber := dialOpenSession(t, ctx, wsURL, "directory-workspace-subscriber")

	// A read without the subscribe object is snapshot-only.
	plainAgents := fetchAgentsWithSubscription(t, ctx, unsubscribed, "agents-plain", nil)
	if id, _ := plainAgents["subscriptionId"].(string); id != "" {
		t.Fatalf("plain agents response echoed a subscription: %+v", plainAgents)
	}
	plainWorkspaces := fetchWorkspacesWithSubscription(t, ctx, unsubscribed, "workspaces-plain", nil, nil, "workspace.list.response")
	if id, _ := plainWorkspaces["subscriptionId"].(string); id != "" {
		t.Fatalf("plain workspaces response echoed a subscription: %+v", plainWorkspaces)
	}

	agentSnapshot := fetchAgentsWithSubscription(t, ctx, agentSubscriber, "agents-subscribe", map[string]any{"subscriptionId": "agent-sub-1"})
	if agentSnapshot["subscriptionId"] != "agent-sub-1" {
		t.Fatalf("agent subscribe response = %+v, want echoed subscriptionId", agentSnapshot)
	}
	if !agentResponseContains(agentSnapshot, agent.ID) {
		t.Fatalf("agent snapshot did not include %s: %+v", agent.ID, agentSnapshot)
	}

	workspaceSnapshot := fetchWorkspacesWithSubscription(t, ctx, workspaceSubscriber, "workspaces-subscribe", map[string]any{}, nil, "workspace.list.response")
	if _, ok := workspaceSnapshot["subscriptionId"]; ok {
		t.Fatalf("empty subscribe object should not invent a subscriptionId: %+v", workspaceSnapshot)
	}
	if !workspaceResponseContains(workspaceSnapshot, workspace.WorkspaceID) {
		t.Fatalf("workspace snapshot did not include %s: %+v", workspace.WorkspaceID, workspaceSnapshot)
	}
	workspaceCursor := sessionSyncCursor(t, workspaceSnapshot)

	// Agent updates go only to the agent-directory subscriber.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "agent.update.request", "requestId": "rename-agent",
		"agentId": agent.ID, "name": "Renamed agent",
	})
	renameAgentResp := readUntilSessionType(t, ctx, owner, "agent.update.response", "")
	if renameAgentResp["requestId"] != "rename-agent" || renameAgentResp["accepted"] != true {
		t.Fatalf("rename agent response = %+v", renameAgentResp)
	}
	agentUpdate := readUntilSessionType(t, ctx, agentSubscriber, "agent_update", "")
	updatedAgent, _ := agentUpdate["agent"].(map[string]any)
	if updatedAgent["id"] != agent.ID || updatedAgent["title"] != "Renamed agent" {
		t.Fatalf("agent update = %+v, want renamed agent", agentUpdate)
	}
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"unsubscribed", unsubscribed},
		{"workspace subscriber", workspaceSubscriber},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "agent-barrier-"+client.name)
		assertAbsentSessionTypes(t, seen, "agent_update")
	}

	// Workspace and project updates go only to the workspace-directory subscriber.
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin-1",
		"workspaceId": workspace.WorkspaceID, "pinned": true,
	})
	pinResp := readUntilSessionType(t, ctx, owner, "workspace.pin.set.response", "")
	if pinResp["accepted"] != true {
		t.Fatalf("pin response = %+v", pinResp)
	}
	workspaceUpdate := readUntilSessionType(t, ctx, workspaceSubscriber, "workspace_update", "")
	updatedWorkspace, _ := workspaceUpdate["workspace"].(map[string]any)
	if workspaceUpdate["kind"] != "upsert" || updatedWorkspace["id"] != workspace.WorkspaceID {
		t.Fatalf("workspace update = %+v, want upsert for %s", workspaceUpdate, workspace.WorkspaceID)
	}
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"unsubscribed", unsubscribed},
		{"agent subscriber", agentSubscriber},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "workspace-barrier-"+client.name)
		assertAbsentSessionTypes(t, seen, "workspace_update")
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "project.rename.request", "requestId": "rename-project",
		"projectId": project.ProjectID, "customName": "Renamed project",
	})
	projectResp := readUntilSessionType(t, ctx, owner, "project.rename.response", "")
	if projectResp["accepted"] != true {
		t.Fatalf("project rename response = %+v", projectResp)
	}
	projectUpdate := readUntilSessionType(t, ctx, workspaceSubscriber, "project.update", "")
	updatedProject, _ := projectUpdate["project"].(map[string]any)
	if updatedProject["projectId"] != project.ProjectID || updatedProject["projectCustomName"] != "Renamed project" {
		t.Fatalf("project update = %+v, want renamed project", projectUpdate)
	}
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"unsubscribed", unsubscribed},
		{"agent subscriber", agentSubscriber},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "project-barrier-"+client.name)
		assertAbsentSessionTypes(t, seen, "project.update")
	}

	// Disconnect releases the subscription; a fresh connection starts unsubscribed and restores
	// both cursor catch-up and live updates only after it subscribes again.
	workspaceSink := connectionSinkForClientID(t, srv, "directory-workspace-subscriber")
	if err := workspaceSubscriber.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, workspaceSink)
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin-offline",
		"workspaceId": workspace.WorkspaceID, "pinned": false,
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.pin.set.response", "")

	reconnected := dialOpenSession(t, ctx, wsURL, "directory-workspace-subscriber")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin-before-subscribe",
		"workspaceId": workspace.WorkspaceID, "pinned": true,
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.pin.set.response", "")
	seen := readSessionTypesUntilPong(t, ctx, reconnected, "reconnected-workspace-idle")
	assertAbsentSessionTypes(t, seen, "workspace_update", "project.update")

	restored := fetchWorkspacesWithSubscription(t, ctx, reconnected, "workspaces-restore", map[string]any{"subscriptionId": "ws-sub-restored"}, workspaceCursor, "workspace.list.response")
	if restored["subscriptionId"] != "ws-sub-restored" {
		t.Fatalf("restored subscribe response = %+v, want echoed subscriptionId", restored)
	}
	restoredSync, _ := restored["sync"].(map[string]any)
	if restoredSync["mode"] != "changes" {
		t.Fatalf("restored workspace sync = %+v, want changes from the saved cursor", restoredSync)
	}
	if !workspaceResponseContains(restored, workspace.WorkspaceID) {
		t.Fatalf("restored workspace changes did not include %s: %+v", workspace.WorkspaceID, restored)
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin-live-after-restore",
		"workspaceId": workspace.WorkspaceID, "pinned": false,
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.pin.set.response", "")
	liveUpdate := readUntilSessionType(t, ctx, reconnected, "workspace_update", "")
	if live, _ := liveUpdate["workspace"].(map[string]any); live["id"] != workspace.WorkspaceID {
		t.Fatalf("live update after restore = %+v", liveUpdate)
	}

	// The agent directory restores the same way after reconnect.
	agentSnapshotCursor := sessionSyncCursor(t, agentSnapshot)
	agentSubscriberSink := connectionSinkForClientID(t, srv, "directory-agent-subscriber")
	if err := agentSubscriber.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, agentSubscriberSink)
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "agent.update.request", "requestId": "rename-agent-offline",
		"agentId": agent.ID, "name": "Renamed offline",
	})
	_ = readUntilSessionType(t, ctx, owner, "agent.update.response", "")
	reconnectedAgent := dialOpenSession(t, ctx, wsURL, "directory-agent-subscriber")
	seen = readSessionTypesUntilPong(t, ctx, reconnectedAgent, "reconnected-agent-idle")
	assertAbsentSessionTypes(t, seen, "agent_update")

	restoredAgent := fetchAgentsWithSubscription(t, ctx, reconnectedAgent, "agents-restore", map[string]any{"subscriptionId": "agent-sub-restored"}, agentSnapshotCursor)
	if !agentResponseContains(restoredAgent, agent.ID) {
		t.Fatalf("restored agent changes did not include %s: %+v", agent.ID, restoredAgent)
	}
	restoredAgentSync, _ := restoredAgent["sync"].(map[string]any)
	if restoredAgentSync["mode"] != "changes" {
		t.Fatalf("restored agent sync = %+v, want changes from the saved cursor", restoredAgentSync)
	}
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "agent.update.request", "requestId": "rename-agent-live",
		"agentId": agent.ID, "name": "Renamed live",
	})
	_ = readUntilSessionType(t, ctx, owner, "agent.update.response", "")
	liveAgentUpdate := readUntilSessionType(t, ctx, reconnectedAgent, "agent_update", "")
	if liveAgent, _ := liveAgentUpdate["agent"].(map[string]any); liveAgent["title"] != "Renamed live" {
		t.Fatalf("live agent update after restore = %+v", liveAgentUpdate)
	}
}

func TestTerminalDirectoryUpdatesReachOnlySubscribedScopesAndRestore(t *testing.T) {
	srv, ctx, wsURL := openSubscriptionTestServer(t)
	dirA, dirB := t.TempDir(), t.TempDir()
	_, workspaceA, err := srv.Store().CreateWorkspaceForDirectory(dirA, "")
	if err != nil {
		t.Fatal(err)
	}
	_, workspaceB, err := srv.Store().CreateWorkspaceForDirectory(dirB, "")
	if err != nil {
		t.Fatal(err)
	}
	owner := dialOpenSession(t, ctx, wsURL, "terminal-owner")
	unsubscribed := dialOpenSession(t, ctx, wsURL, "terminal-unsubscribed")
	subscriberA := dialOpenSession(t, ctx, wsURL, "terminal-subscriber-a")
	subscriberB := dialOpenSession(t, ctx, wsURL, "terminal-subscriber-b")

	subscribeTerminalsScope(t, ctx, subscriberA, dirA, workspaceA.WorkspaceID)
	subscribeTerminalsScope(t, ctx, subscriberB, dirB, workspaceB.WorkspaceID)

	command, args := tokenWritingShell(t)
	terminalA := createTerminalInScope(t, ctx, owner, "create-a", dirA, workspaceA.WorkspaceID, command, args)
	eventA := readUntilSessionType(t, ctx, subscriberA, "terminals_changed", "")
	if eventA["cwd"] != dirA || !terminalPayloadHasID(eventA, terminalA) {
		t.Fatalf("workspace A terminal event = %+v, want %s in %s", eventA, terminalA, dirA)
	}
	if ids := terminalPayloadIDs(eventA); len(ids) != 1 {
		t.Fatalf("workspace A terminal event ids = %v, want only its terminal", ids)
	}
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"unsubscribed", unsubscribed},
		{"workspace B subscriber", subscriberB},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "terminal-a-barrier-"+client.name)
		assertAbsentSessionTypes(t, seen, "terminals_changed")
	}

	terminalB := createTerminalInScope(t, ctx, owner, "create-b", dirB, workspaceB.WorkspaceID, command, args)
	eventB := readUntilSessionType(t, ctx, subscriberB, "terminals_changed", "")
	if eventB["cwd"] != dirB || !terminalPayloadHasID(eventB, terminalB) || terminalPayloadHasID(eventB, terminalA) {
		t.Fatalf("workspace B terminal event = %+v, want only %s", eventB, terminalB)
	}
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"unsubscribed", unsubscribed},
		{"workspace A subscriber", subscriberA},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "terminal-b-barrier-"+client.name)
		assertAbsentSessionTypes(t, seen, "terminals_changed")
	}

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.rename.request", "requestId": "rename-a",
		"terminalId": terminalA, "title": "Renamed A",
	})
	_ = readUntilSessionType(t, ctx, owner, "terminal.rename.response", "")
	renamedA := readUntilSessionType(t, ctx, subscriberA, "terminals_changed", "")
	if !terminalPayloadHasTitle(renamedA, terminalA, "Renamed A") {
		t.Fatalf("rename event = %+v, want renamed terminal", renamedA)
	}
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"unsubscribed", unsubscribed},
		{"workspace B subscriber", subscriberB},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "rename-a-barrier-"+client.name)
		assertAbsentSessionTypes(t, seen, "terminals_changed")
	}

	// A second scope on one socket receives its own events and unsubscribing one scope leaves the
	// other scope intact.
	subscribeTerminalsScope(t, ctx, subscriberA, dirB, workspaceB.WorkspaceID)
	unsubscribeTerminalsScope(t, ctx, subscriberA, dirA, workspaceA.WorkspaceID)
	seen := readSessionTypesUntilPong(t, ctx, subscriberA, "unsubscribe-a-processed")
	assertAbsentSessionTypes(t, seen, "terminals_changed")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.rename.request", "requestId": "rename-a-after-unsubscribe",
		"terminalId": terminalA, "title": "Renamed A again",
	})
	_ = readUntilSessionType(t, ctx, owner, "terminal.rename.response", "")
	seen = readSessionTypesUntilPong(t, ctx, subscriberA, "rename-a-after-unsubscribe-barrier")
	assertAbsentSessionTypes(t, seen, "terminals_changed")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.rename.request", "requestId": "rename-b",
		"terminalId": terminalB, "title": "Renamed B",
	})
	_ = readUntilSessionType(t, ctx, owner, "terminal.rename.response", "")
	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{"workspace A subscriber with B scope", subscriberA},
		{"workspace B subscriber", subscriberB},
	} {
		event := readUntilSessionType(t, ctx, client.conn, "terminals_changed", "")
		if !terminalPayloadHasTitle(event, terminalB, "Renamed B") {
			t.Fatalf("%s rename B event = %+v", client.name, event)
		}
	}
	seen = readSessionTypesUntilPong(t, ctx, unsubscribed, "rename-b-unsubscribed-barrier")
	assertAbsentSessionTypes(t, seen, "terminals_changed")

	// Disconnect releases the directory subscription; reconnecting starts unsubscribed and only
	// receives current terminal state after subscribing again.
	subscriberBSink := connectionSinkForClientID(t, srv, "terminal-subscriber-b")
	if err := subscriberB.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, subscriberBSink)
	terminalC := createTerminalInScope(t, ctx, owner, "create-c", dirB, workspaceB.WorkspaceID, command, args)
	reconnected := dialOpenSession(t, ctx, wsURL, "terminal-subscriber-reconnected")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.rename.request", "requestId": "rename-b-before-subscribe",
		"terminalId": terminalB, "title": "Renamed B before subscribe",
	})
	_ = readUntilSessionType(t, ctx, owner, "terminal.rename.response", "")
	seen = readSessionTypesUntilPong(t, ctx, reconnected, "terminal-reconnected-idle")
	assertAbsentSessionTypes(t, seen, "terminals_changed")

	subscribeTerminalsScope(t, ctx, reconnected, dirB, workspaceB.WorkspaceID)
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.rename.request", "requestId": "rename-b-after-subscribe",
		"terminalId": terminalB, "title": "Renamed B after subscribe",
	})
	_ = readUntilSessionType(t, ctx, owner, "terminal.rename.response", "")
	restored := readUntilSessionType(t, ctx, reconnected, "terminals_changed", "")
	if !terminalPayloadHasID(restored, terminalB) || !terminalPayloadHasID(restored, terminalC) {
		t.Fatalf("restored terminal event = %+v, want %s and %s", restored, terminalB, terminalC)
	}
	if !terminalPayloadHasTitle(restored, terminalB, "Renamed B after subscribe") {
		t.Fatalf("restored terminal event missing current title: %+v", restored)
	}
}

func subscribeTerminalsScope(t *testing.T, ctx context.Context, ws *websocket.Conn, cwd, workspaceID string) {
	t.Helper()
	requestID := "sub_dirs_" + cwd
	message := map[string]any{"type": "terminal.list.subscribe.request", "cwd": cwd, "requestId": requestID}
	if workspaceID != "" {
		message["workspaceId"] = workspaceID
	}
	sendSessionFrame(t, ctx, ws, message)
	_ = readUntilSessionType(t, ctx, ws, "terminal.list.subscribe.response", "")
}

func unsubscribeTerminalsScope(t *testing.T, ctx context.Context, ws *websocket.Conn, cwd, workspaceID string) {
	t.Helper()
	requestID := "unsub_dirs_" + cwd
	message := map[string]any{"type": "terminal.list.unsubscribe.request", "cwd": cwd, "requestId": requestID}
	if workspaceID != "" {
		message["workspaceId"] = workspaceID
	}
	sendSessionFrame(t, ctx, ws, message)
	_ = readUntilSessionType(t, ctx, ws, "terminal.list.unsubscribe.response", "")
}

func createTerminalInScope(t *testing.T, ctx context.Context, ws *websocket.Conn, requestID, cwd, workspaceID, command string, args []string) string {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "terminal.create.request", "requestId": requestID,
		"cwd": cwd, "workspaceId": workspaceID, "command": command, "args": args,
	})
	payload := readUntilSessionType(t, ctx, ws, "terminal.create.response", "")
	if errText, _ := payload["error"].(string); errText != "" {
		t.Fatalf("create terminal %s failed: %s", requestID, errText)
	}
	terminal, _ := payload["terminal"].(map[string]any)
	id, _ := terminal["id"].(string)
	if id == "" {
		t.Fatalf("create terminal %s response missing terminal id: %+v", requestID, payload)
	}
	return id
}

func terminalPayloadIDs(payload map[string]any) []string {
	rawTerminals, _ := payload["terminals"].([]any)
	ids := make([]string, 0, len(rawTerminals))
	for _, raw := range rawTerminals {
		terminal, _ := raw.(map[string]any)
		if id, _ := terminal["id"].(string); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func terminalPayloadHasID(payload map[string]any, terminalID string) bool {
	for _, id := range terminalPayloadIDs(payload) {
		if id == terminalID {
			return true
		}
	}
	return false
}

func terminalPayloadHasTitle(payload map[string]any, terminalID, title string) bool {
	rawTerminals, _ := payload["terminals"].([]any)
	for _, raw := range rawTerminals {
		terminal, _ := raw.(map[string]any)
		if terminal["id"] == terminalID && terminal["title"] == title {
			return true
		}
	}
	return false
}

func TestTerminalStreamReachesOnlySubscribersAndResumesAfterReconnect(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the echo terminal fixture")
	}
	scriptPath := filepath.Join(t.TempDir(), "echo-terminal.cjs")
	script := `const readline = require("node:readline");
const rl = readline.createInterface({ input: process.stdin });
rl.on("line", (line) => process.stdout.write("echo:" + line + "\r\n"));
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	srv, ctx, wsURL := openSubscriptionTestServer(t)
	owner := dialOpenSession(t, ctx, wsURL, "terminal-stream-owner")
	subscriber := dialOpenSession(t, ctx, wsURL, "terminal-stream-subscriber")
	unsubscribed := dialOpenSession(t, ctx, wsURL, "terminal-stream-unsubscribed")
	terminalID := createTerminalInScope(t, ctx, owner, "create-stream", t.TempDir(), "", node, []string{scriptPath})

	subscribeTerminalStream(t, ctx, subscriber, terminalID)
	sendTerminalInput(t, ctx, owner, terminalID, "one\r")
	live := readTerminalOutputUntil(t, ctx, subscriber, "echo:one")
	if !strings.Contains(live, "echo:one") {
		t.Fatalf("subscribed terminal output = %q, want echo:one", live)
	}
	_, idleBinaries := readPongTrackingBinary(t, ctx, unsubscribed, "terminal-stream-idle")
	if len(idleBinaries) != 0 {
		t.Fatalf("unsubscribed session received %d terminal binary frames", len(idleBinaries))
	}

	// Unsubscribing stops live output while the terminal keeps producing and backlog keeps the line.
	sendSessionFrame(t, ctx, subscriber, map[string]any{
		"type": "terminal.unsubscribe.request", "requestId": "unsub_stream", "terminalId": terminalID,
	})
	_ = readUntilSessionType(t, ctx, subscriber, "terminal.unsubscribe.response", "")
	_, binaries := readPongTrackingBinary(t, ctx, subscriber, "terminal-stream-unsubscribed")
	if len(binaries) != 0 {
		t.Fatalf("unsubscribed session still received %d terminal frames", len(binaries))
	}
	sendTerminalInput(t, ctx, owner, terminalID, "two\r")
	waitForCondition(t, 10*time.Second, func() bool {
		return strings.Contains(capturedTerminalText(t, ctx, owner, terminalID), "echo:two")
	}, "terminal backlog to contain echo:two")
	_, binaries = readPongTrackingBinary(t, ctx, subscriber, "terminal-stream-after-two")
	if len(binaries) != 0 {
		t.Fatalf("unsubscribed session received %d terminal frames after new output", len(binaries))
	}

	// Reconnect and subscribe again: the new socket replays the backlog in order.
	subscriberSink := connectionSinkForClientID(t, srv, "terminal-stream-subscriber")
	if err := subscriber.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, subscriberSink)
	reconnected := dialOpenSession(t, ctx, wsURL, "terminal-stream-reconnected")
	subscribeTerminalStream(t, ctx, reconnected, terminalID)
	replay := readTerminalOutputUntil(t, ctx, reconnected, "echo:two")
	oneIndex, twoIndex := strings.Index(replay, "echo:one"), strings.Index(replay, "echo:two")
	if oneIndex < 0 || twoIndex <= oneIndex {
		t.Fatalf("reconnected terminal replay is incomplete or out of order: %q", replay)
	}
}

func subscribeTerminalStream(t *testing.T, ctx context.Context, ws *websocket.Conn, terminalID string) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "terminal.subscribe.request", "requestId": "sub_stream_" + terminalID,
		"terminalId": terminalID, "restore": map[string]any{"mode": "live"},
	})
	_ = readUntilSessionType(t, ctx, ws, "terminal.subscribe.response", "")
}

func sendTerminalInput(t *testing.T, ctx context.Context, ws *websocket.Conn, terminalID, data string) {
	t.Helper()
	requestID := "input_" + terminalID
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "terminal.input.request", "requestId": requestID, "terminalId": terminalID,
		"message": map[string]any{"type": "input", "data": data},
	})
	_ = readUntilSessionType(t, ctx, ws, "terminal.input.response", "")
}

func readTerminalOutputUntil(t *testing.T, ctx context.Context, ws *websocket.Conn, want string) string {
	t.Helper()
	var output strings.Builder
	for !strings.Contains(output.String(), want) {
		kind, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("reading terminal output until %q: %v (got %q)", want, err, output.String())
		}
		if kind != websocket.MessageBinary {
			continue
		}
		decoded, err := terminal.DecodeFrame(data)
		if err == nil && decoded.Opcode == terminal.OpcodeOutput {
			output.Write(decoded.Payload)
		}
	}
	return output.String()
}

func readPongTrackingBinary(t *testing.T, ctx context.Context, ws *websocket.Conn, requestID string) ([]string, [][]byte) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "ping", "requestId": requestID, "connectionSentAt": 1})
	var types []string
	var binaries [][]byte
	for {
		kind, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for pong %s: %v", requestID, err)
		}
		if kind == websocket.MessageBinary {
			binaries = append(binaries, append([]byte(nil), data...))
			continue
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
			continue
		}
		types = append(types, envelope.Message.Type)
		if envelope.Message.Type == "pong" && envelope.Message.Payload["requestId"] == requestID {
			return types, binaries
		}
	}
}

func TestLabelEventsTargetLabelAndDirectorySubscribersConsistently(t *testing.T) {
	srv, ctx, wsURL := openSubscriptionTestServer(t)
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := dialOpenSession(t, ctx, wsURL, "label-event-owner")
	labelSubscriber := dialOpenSession(t, ctx, wsURL, "label-event-label-sub")
	workspaceSubscriber := dialOpenSession(t, ctx, wsURL, "label-event-workspace-sub")
	idle := dialOpenSession(t, ctx, wsURL, "label-event-idle")
	boolSubscriber := dialOpenSession(t, ctx, wsURL, "label-event-bool-sub")

	sendSessionFrame(t, ctx, labelSubscriber, map[string]any{
		"type": "workspace.label.list.request", "requestId": "label-sub",
		"subscribe": map[string]any{"subscriptionId": "labels-event-sub"},
	})
	_ = readUntilSessionType(t, ctx, labelSubscriber, "workspace.label.list.response", "")
	fetchWorkspacesWithSubscription(t, ctx, workspaceSubscriber, "label-workspace-sub", map[string]any{}, nil, "workspace.list.response")
	// A boolean here is not a subscription and must leave this socket snapshot-only.
	sendSessionFrame(t, ctx, boolSubscriber, map[string]any{
		"type": "workspace.label.list.request", "requestId": "label-bool",
		"subscribe": true,
	})
	_ = readUntilSessionType(t, ctx, boolSubscriber, "workspace.label.list.response", "")

	assign := func(requestID, name string) {
		t.Helper()
		sendSessionFrame(t, ctx, owner, map[string]any{
			"type": "workspace.label.assignment.set.request", "requestId": requestID,
			"workspaceId": workspace.WorkspaceID,
			"label":       map[string]any{"name": name, "color": "red"}, "assigned": true,
		})
		resp := readUntilSessionType(t, ctx, owner, "workspace.label.assignment.set.response", "")
		if resp["requestId"] != requestID {
			t.Fatalf("assignment response = %+v", resp)
		}
	}
	labelUpdate := func(wantKind string) map[string]any {
		t.Helper()
		update := readUntilSessionType(t, ctx, labelSubscriber, "workspace.label.update", "")
		if update["kind"] != wantKind {
			t.Fatalf("label update = %+v, want %s", update, wantKind)
		}
		return update
	}
	workspaceUpdate := func(wantLabels []string) map[string]any {
		t.Helper()
		update := readUntilSessionType(t, ctx, workspaceSubscriber, "workspace_update", "")
		descriptor, _ := update["workspace"].(map[string]any)
		rawLabels, _ := descriptor["labels"].([]any)
		labels := make([]string, 0, len(rawLabels))
		for _, raw := range rawLabels {
			if label, ok := raw.(string); ok {
				labels = append(labels, label)
			}
		}
		if len(labels) != len(wantLabels) {
			t.Fatalf("workspace_update labels = %v, want %v: %+v", labels, wantLabels, update)
		}
		for index := range wantLabels {
			if labels[index] != wantLabels[index] {
				t.Fatalf("workspace_update labels = %v, want %v: %+v", labels, wantLabels, update)
			}
		}
		return update
	}
	assertCrossBoundary := func(barrier string) {
		t.Helper()
		seen := readSessionTypesUntilPong(t, ctx, labelSubscriber, barrier+"-label")
		assertAbsentSessionTypes(t, seen, "workspace_update", "project.update")
		seen = readSessionTypesUntilPong(t, ctx, workspaceSubscriber, barrier+"-workspace")
		assertAbsentSessionTypes(t, seen, "workspace.label.update")
		for _, client := range []struct {
			name string
			conn *websocket.Conn
		}{
			{"idle", idle},
			{"boolean subscriber", boolSubscriber},
		} {
			seen = readSessionTypesUntilPong(t, ctx, client.conn, barrier+"-"+client.name)
			assertAbsentSessionTypes(t, seen, "workspace.label.update", "workspace_update", "project.update")
		}
	}

	assign("assign-a", "A")
	firstUpdate := labelUpdate("upsert")
	if label, _ := firstUpdate["label"].(map[string]any); label["name"] != "A" {
		t.Fatalf("first label update = %+v", firstUpdate)
	}
	workspaceUpdate([]string{"A"})
	assertCrossBoundary("after-assign")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.label.update.request", "requestId": "rename-a",
		"name": "A", "newName": "B",
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.label.update.response", "")
	renameUpdate := labelUpdate("upsert")
	if label, _ := renameUpdate["label"].(map[string]any); label["name"] != "B" || renameUpdate["previousName"] != "A" {
		t.Fatalf("rename label update = %+v", renameUpdate)
	}
	workspaceUpdate([]string{"B"})
	assertCrossBoundary("after-rename")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.label.delete.request", "requestId": "delete-b", "name": "B",
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.label.delete.response", "")
	removeUpdate := labelUpdate("remove")
	if removeUpdate["name"] != "B" {
		t.Fatalf("delete label update = %+v", removeUpdate)
	}
	workspaceUpdate([]string{})
	assertCrossBoundary("after-delete")
}

func TestDirectorySubscribeObjectRejectsInvalidSubscriptions(t *testing.T) {
	srv, ctx, wsURL := openSubscriptionTestServer(t)
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	agent := store.AgentRecord{
		ID:             "agent-bool-subscribe",
		Provider:       "pi",
		Cwd:            workspace.Cwd,
		WorkspaceID:    workspace.WorkspaceID,
		Title:          strPtr("Bool agent"),
		CreatedAt:      now,
		UpdatedAt:      now,
		LastActivityAt: now,
		LastStatus:     "idle",
		Labels:         map[string]string{},
	}
	if err := srv.Store().UpsertAgent(agent); err != nil {
		t.Fatal(err)
	}
	owner := dialOpenSession(t, ctx, wsURL, "bool-owner")
	client := dialOpenSession(t, ctx, wsURL, "bool-client")

	// Directory IDs may be omitted, but an explicit null is not a string.
	fetchAgentsWithSubscription(t, ctx, client, "agents-bool", true)
	fetchWorkspacesWithSubscription(t, ctx, client, "workspaces-bool", true, nil, "workspace.list.response")
	nullID := map[string]any{"subscriptionId": nil}
	fetchAgentsWithSubscription(t, ctx, client, "agents-null-id", nullID)
	fetchWorkspacesWithSubscription(t, ctx, client, "workspaces-null-id", nullID, nil, "workspace.list.response")

	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "agent.update.request", "requestId": "rename-bool-agent",
		"agentId": agent.ID, "name": "After bool",
	})
	_ = readUntilSessionType(t, ctx, owner, "agent.update.response", "")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin-after-bool",
		"workspaceId": workspace.WorkspaceID, "pinned": true,
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.pin.set.response", "")
	seen := readSessionTypesUntilPong(t, ctx, client, "bool-subscribe-idle")
	assertAbsentSessionTypes(t, seen, "agent_update", "workspace_update", "project.update")

	// The canonical object form subscribes even without a subscriptionId.
	fetchAgentsWithSubscription(t, ctx, client, "agents-object", map[string]any{})
	fetchWorkspacesWithSubscription(t, ctx, client, "workspaces-object", map[string]any{}, nil, "workspace.list.response")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "agent.update.request", "requestId": "rename-object-agent",
		"agentId": agent.ID, "name": "After object",
	})
	_ = readUntilSessionType(t, ctx, owner, "agent.update.response", "")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "workspace.pin.set.request", "requestId": "pin-after-object",
		"workspaceId": workspace.WorkspaceID, "pinned": false,
	})
	_ = readUntilSessionType(t, ctx, owner, "workspace.pin.set.response", "")
	agentUpdate := readUntilSessionType(t, ctx, client, "agent_update", "")
	if updated, _ := agentUpdate["agent"].(map[string]any); updated["title"] != "After object" {
		t.Fatalf("agent update after subscribe object = %+v", agentUpdate)
	}
	workspaceUpdate := readUntilSessionType(t, ctx, client, "workspace_update", "")
	if updated, _ := workspaceUpdate["workspace"].(map[string]any); updated["id"] != workspace.WorkspaceID {
		t.Fatalf("workspace update after subscribe object = %+v", workspaceUpdate)
	}
}

func TestTerminalSnapshotThenExactResume(t *testing.T) {
	_, ctx, url := openSubscriptionTestServer(t)
	owner := dialOpenSession(t, ctx, url, "snapshot-owner")
	viewer := dialOpenSession(t, ctx, url, "snapshot-viewer")
	viewer.SetReadLimit(4 << 20)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	id := createTerminalInScope(t, ctx, owner, "create-snapshot", t.TempDir(), "", node, []string{"-e", `process.stdin.setRawMode(true);process.stdout.write("first");process.stdin.on("data",b=>process.stdout.write(":"+b.toString("hex")))`})
	waitForTerminalOutput(t, ctx, owner, id, "first")
	attach := func(resume bool) [][]byte {
		sendSessionFrame(t, ctx, viewer, map[string]any{"type": "terminal.subscribe.request", "requestId": "attach", "terminalId": id, "restore": map[string]any{"mode": "visible-snapshot", "resume": resume}})
		_ = readUntilSessionType(t, ctx, viewer, "terminal.subscribe.response", "")
		_, frames := readPongTrackingBinary(t, ctx, viewer, "barrier")
		return frames
	}
	frames := attach(false)
	if len(frames) != 1 || frames[0][0] != byte(terminal.OpcodeSnapshot) {
		t.Fatalf("want one snapshot, got %d frames", len(frames))
	}
	sendSessionFrame(t, ctx, viewer, map[string]any{"type": "terminal.unsubscribe.request", "requestId": "hide", "terminalId": id})
	_ = readUntilSessionType(t, ctx, viewer, "terminal.unsubscribe.response", "")
	sendTerminalInput(t, ctx, owner, id, "中🙂")
	waitForTerminalOutput(t, ctx, owner, id, ":e4b8adf09f9982")
	frames = attach(true)
	if len(frames) != 1 || frames[0][0] != byte(terminal.OpcodeOutput) || string(frames[0][2:]) != ":e4b8adf09f9982" {
		t.Fatalf("resume frames %q", frames)
	}
	if frames = attach(true); len(frames) != 0 {
		t.Fatalf("duplicate resume %q", frames)
	}
	sendTerminalInput(t, ctx, owner, id, "z")
	if got := readTerminalOutputUntil(t, ctx, viewer, ":7a"); got != ":7a" {
		t.Fatalf("live %q", got)
	}
}
