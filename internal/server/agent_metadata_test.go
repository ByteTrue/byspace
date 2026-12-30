package server

import (
	"reflect"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

func TestScopedAgentMetadataPatch(t *testing.T) {
	f := newSessionScopeFixture(t)
	type object = map[string]any
	patch := func(id string, values object) object {
		return object{"type": "agent.metadata.update.request", "requestId": id, "agentId": f.agentA.ID, "patch": values}
	}
	sendSessionFrame(t, f.ctx, f.ownerWS, object{"type": "agent.update.request", "requestId": "rename", "agentId": f.agentA.ID, "name": "Keep", "labels": object{"team": "blue"}})
	readSessionResponseForRequest(t, f.ctx, f.ownerWS, "agent.update.response", "rename")
	observer := dialOpenSession(t, f.ctx, f.wsURL, "metadata-observer")
	fetchAgentsWithSubscription(t, f.ctx, observer, "observe", object{})
	start := make(chan struct{})
	var writers sync.WaitGroup
	for ws, msg := range map[*websocket.Conn]object{
		f.ownerWS:  patch("one", object{"card": object{"old": true}, "drop": "it", "owner": true}),
		f.scopedWS: patch("two", object{"keep": []any{"ok", false}}),
	} {
		writers.Go(func() {
			<-start
			sendSessionFrame(t, f.ctx, ws, msg)
		})
	}
	close(start)
	writers.Wait()
	for id, ws := range map[string]*websocket.Conn{"one": f.ownerWS, "two": f.scopedWS} {
		kind, result := readSessionResponseForTestRequest(t, f.ctx, ws, id)
		if kind != "agent.metadata.update.response" || result["accepted"] != true {
			t.Fatalf("%s: %s %v", id, kind, result)
		}
	}
	for range 2 {
		event := readUntilSessionType(t, f.ctx, observer, "agent_update", "")
		a := event["agent"].(object)
		if a["id"] != f.agentA.ID || a["metadata"] == nil {
			t.Fatalf("patch event: %v", event)
		}
	}
	want := object{"owner": true, "card": object{"new": true}, "keep": []any{"ok", false}}
	for _, id := range []string{"replace", "retry"} {
		sendSessionFrame(t, f.ctx, f.scopedWS, patch(id, object{"card": object{"new": true}, "drop": nil}))
		result := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "agent.metadata.update.response", id)
		if !reflect.DeepEqual(result["metadata"], want) {
			t.Fatalf("%s: %v", id, result)
		}
	}
	bad := patch("denied", object{"unauthorized": true})
	bad["agentId"] = f.agentB.ID
	expectScopedAccessDenied(t, f, bad)
	sendSessionFrame(t, f.ctx, f.scopedWS, patch("bad", object{"keep": nil, " ": true}))
	if result := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "agent.metadata.update.response", "bad"); result["accepted"] != false || result["error"] == nil {
		t.Fatalf("bad patch: %v", result)
	}
	ws := dialOpenSession(t, f.ctx, f.wsURL, "reopen")
	sendSessionFrame(t, f.ctx, ws, object{"type": "agent.list.request", "requestId": "read"})
	rows := readSessionResponseForRequest(t, f.ctx, ws, "agent.list.response", "read")["entries"].([]any)
	found := false
	for _, row := range rows {
		a := row.(object)["agent"].(object)
		if a["id"] == f.agentB.ID && a["metadata"] != nil {
			t.Fatal("denied patch changed sibling")
		}
		if a["id"] == f.agentA.ID {
			if a["title"] != "Keep" || a["labels"].(object)["team"] != "blue" || !reflect.DeepEqual(a["metadata"], want) {
				t.Fatalf("reopened: %v", a)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("missing agent")
	}
}

func TestAgentMetadataReplacedGrant(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := ordinaryAgentRecord("target", "ws", "idle")
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	ctx := replacedWorkspaceGrant(t, srv, sink)
	srv.handleAgentMetadataUpdate(ctx, sink, []byte(`{"type":"agent.metadata.update.request","requestId":"old","agentId":"target","patch":{"private":true}}`))
	got, err := srv.store.GetAgent(rec.ID)
	if err != nil || got == nil || len(got.Metadata) != 0 {
		t.Fatalf("revoked mutation reached storage: %v %v", got, err)
	}
	if reply := decodeLastSessionPayload(t, sink, "rpc_error"); reply["code"] != "access_denied" || reply["metadata"] != nil {
		t.Fatal(reply)
	}
}
