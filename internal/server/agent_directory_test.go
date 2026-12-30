package server

import (
	"testing"

	"github.com/coder/websocket"
)

func TestAgentBackgroundDirectory(t *testing.T) {
	clearAdmissionOverrides(t)
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv, ctx, url := openAuthorizationTestServer(t)
	dir := t.TempDir()
	_, ws, err := srv.store.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner := dialOpenSession(t, ctx, url, "creator")
	main := dialOpenSession(t, ctx, url, "ordinary")
	all := dialOpenSession(t, ctx, url, "inclusive")
	type object = map[string]any
	list := func(conn *websocket.Conn, id string, inclusive bool, cursor object) object {
		t.Helper()
		sendSessionFrame(t, ctx, conn, object{"type": "agent.list.request", "requestId": id, "sync": cursor, "subscribe": object{}, "includeBackground": inclusive})
		return readSessionResponseForRequest(t, ctx, conn, "agent.list.response", id)
	}
	normal := sessionSyncCursor(t, list(main, "normal", false, object{}))
	inclusive := sessionSyncCursor(t, list(all, "all", true, object{}))
	sendSessionFrame(t, ctx, owner, object{"type": "agent.create.request", "requestId": "create", "workspaceId": ws.WorkspaceID, "config": object{"provider": "mock", "cwd": dir}, "background": true})
	created := readSessionResponseForRequest(t, ctx, owner, "agent.create.response", "create")
	agent, _ := created["agent"].(object)
	id, _ := agent["id"].(string)
	if id == "" || agent["background"] != true || agent["workspaceId"] != ws.WorkspaceID {
		t.Fatalf("background create: %v", created)
	}
	if normal["generation"] == inclusive["generation"] {
		t.Error("both views share a generation")
	}
	assertAbsentSessionTypes(t, readSessionTypesUntilPong(t, ctx, main, "ordinary-barrier"), "agent_update")
	event := readUntilSessionType(t, ctx, all, "agent_update", "")
	if event["agent"].(object)["id"] != id || event["generation"] != inclusive["generation"] {
		t.Fatalf("inclusive event: %v", event)
	}
	if got := list(main, "delta", false, normal); agentResponseContains(got, id) || len(got["sync"].(object)["removals"].([]any)) != 0 {
		t.Fatalf("default delta: %v", got)
	}
	if got := list(all, "inclusive-delta", true, inclusive); !agentResponseContains(got, id) {
		t.Fatalf("inclusive delta: %v", got)
	}
	if got := list(main, "wrong", false, inclusive); agentResponseContains(got, id) || got["sync"].(object)["reason"] != "generation_changed" {
		t.Fatalf("crossed cursor: %v", got)
	}
	// A one-shot inclusive lookup must leave the existing default subscription intact.
	sendSessionFrame(t, ctx, main, object{"type": "agent.list.request", "requestId": "peek", "includeBackground": true})
	if !agentResponseContains(readSessionResponseForRequest(t, ctx, main, "agent.list.response", "peek"), id) {
		t.Fatal("missing inclusive lookup")
	}
	sendSessionFrame(t, ctx, owner, object{"type": "agent.metadata.update.request", "agentId": id, "requestId": "patch", "patch": object{"card": "done"}})
	if got := readSessionResponseForRequest(t, ctx, owner, "agent.metadata.update.response", "patch"); got["accepted"] != true {
		t.Fatalf("patch: %v", got)
	}
	assertAbsentSessionTypes(t, readSessionTypesUntilPong(t, ctx, main, "peek-barrier"), "agent_update")
	sendSessionFrame(t, ctx, owner, object{"type": "agent.history.list.request", "requestId": "history"})
	if !agentResponseContains(readSessionResponseForRequest(t, ctx, owner, "agent.history.list.response", "history"), id) {
		t.Fatal("background agent missing from history")
	}
	sendSessionFrame(t, ctx, owner, object{"type": "agent.archive.request", "requestId": "archive", "agentId": id})
	if got := readSessionResponseForRequest(t, ctx, owner, "agent.archive.response", "archive"); got["archivedAt"] == nil || got["agentId"] != id {
		t.Fatalf("archive: %v", got)
	}
	if got := list(all, "after", true, object{}); agentResponseContains(got, id) {
		t.Fatal("archived agent stayed active")
	}
}

func TestPrivateAgentDiscovery(t *testing.T) {
	srv, sink := throwawayVisibilityServer(t)
	rec := ordinaryAgentRecord("private", "ws", "idle")
	rec.Internal = true
	rec.Title = strPtr("Private helper")
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	srv.handleFetchAgents(t.Context(), sink, "agent.history.list.request", []byte(`{"requestId":"search","searchQuery":"Private","includeBackground":true}`))
	if got := lastSessionPayload[fetchAgentsTestResponse](t, sink, "agent.history.list.response"); len(got.Entries) != 0 {
		t.Error("private search result")
	}
	srv.broadcastAgentUpdate(rec)
	srv.broadcastAgentAttention(rec, "finished", rec.UpdatedAt)
	if len(attentionFrames(t, sink)) != 0 {
		t.Error("private attention event")
	}
	srv.discardCreatedAgent(nil, rec.ID)
	ephemeral := throwawayChiefRecord("private-turn", "ws", "idle")
	if err := srv.store.UpsertAgent(ephemeral); err != nil {
		t.Fatal(err)
	}
	srv.discardCreatedAgent(nil, ephemeral.ID)
	if hasBroadcastFrameMatching(sink, "agent_update", ephemeral.ID) {
		t.Error("throwaway removal")
	}
	if hasBroadcastFrameMatching(sink, "agent_update", rec.ID) {
		t.Error("private update or removal")
	}
}

func TestAgentDirectoryPageView(t *testing.T) {
	srv, ctx, url := openAuthorizationTestServer(t)
	conn := dialOpenSession(t, ctx, url, "pager")
	type object = map[string]any
	for _, id := range []string{"a", "b", "c"} {
		rec := ordinaryAgentRecord(id, "workspace", "idle")
		rec.Title = strPtr(id)
		rec.Background = id == "b"
		if err := srv.store.UpsertAgent(rec); err != nil {
			t.Fatal(err)
		}
	}
	page := func(id string, inclusive bool, cursor, want string) string {
		t.Helper()
		sendSessionFrame(t, ctx, conn, object{"type": "agent.list.request", "requestId": id, "includeBackground": inclusive, "page": object{"limit": 1, "cursor": cursor}, "sort": []object{{"key": "title", "direction": "asc"}}})
		response := readSessionResponseForRequest(t, ctx, conn, "agent.list.response", id)
		if !agentResponseContains(response, want) {
			t.Fatalf("%s expected %s: %v", id, want, response)
		}
		next, _ := response["pageInfo"].(object)["nextCursor"].(string)
		return next
	}
	standard := page("standard", false, "", "a")
	inclusive := page("inclusive", true, "", "a")
	page("standard-next", false, standard, "c")
	page("inclusive-next", true, inclusive, "b")
	page("switch", false, inclusive, "a")
	page("switch-back", true, standard, "a")
}

func TestPrivateAgentPermissionEvents(t *testing.T) {
	srv, sink := throwawayVisibilityServer(t)
	rec := throwawayChiefRecord("private-turn", "ws", "running")
	rec.Cwd = t.TempDir()
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	peer := &idleStubSession{}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	inbound := srv.openInboundSession(t.Context(), sink)
	defer inbound.cancelSession()
	inbound.handleTextFrame(subscribeFrame(t, "watch", []string{rec.ID}))
	sink.reset()
	peer.emit(map[string]any{"type": "permission_requested", "request": map[string]any{"id": "question", "kind": "tool", "input": map[string]any{}}})
	assertAbsentSessionTypes(t, sessionTypes(sink), "agent_stream", "agent.permission.requested", "agent_attention_required", "agent_update")
}
