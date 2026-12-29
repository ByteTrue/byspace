package server

import (
	"context"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefPiImportDoesNotAdopt(t *testing.T) {
	srv, _ := chiefPiToolFixture(t, false, false)
	cwd := t.TempDir()
	file := writeChiefNativeSession(t, t.TempDir(), cwd, "imported", "Existing work", time.Now())
	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, request(t, map[string]any{
		"type": "agent.import.request", "requestId": "import", "providerId": "pi", "providerHandleId": file, "cwd": cwd,
		"labels": map[string]string{"byspace.chief-follow-agent-id": "chief", "role": "builder"},
	}))
	resp := lastSessionPayload[struct {
		Agent struct{ Labels map[string]string }
	}](t, sink, "agent.import.response")
	if resp.Agent.Labels["role"] != "builder" || resp.Agent.Labels["byspace.chief-follow-agent-id"] != "" {
		t.Fatalf("imported labels = %v", resp.Agent.Labels)
	}
}

func TestChiefAdoptedQuestion(t *testing.T) {
	srv, _, sink := newQuestionResponseFixture(t, "running", "target")
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	srv.bindSinkAgentIdentity(sink, main.ID)
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "agent.update.request", "requestId": "follow", "agentId": questionResponseAgentID,
		"labels": map[string]string{"byspace.chief-follow-agent-id": main.ID},
	}))
	if got := decodeLastSessionPayload(t, sink, "agent.update.response"); got["accepted"] != true {
		t.Fatal(got)
	}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "agent.permission.respond.request", "requestId": permissionTestHandle(srv, questionResponseAgentID, "target"), "agentId": questionResponseAgentID,
		"response": map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]string{"Answer": "arm64 per build file"}}},
	}))
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "agent.get.request", "requestId": "inspect", "agentId": questionResponseAgentID, "includeInputs": true,
	}))
	info := decodeLastSessionPayload(t, sink, "agent.get.response")
	inputs := info["recentInputs"].([]any)
	if len(inputs) != 1 || inputs[0].(map[string]any)["actorAgentId"] != main.ID {
		t.Fatalf("adopted question answer = %v", inputs)
	}
}

func TestChiefExplicitAdoption(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	parent := "original"
	putAgent(t, srv, "worker", "project", "idle", func(rec *store.AgentRecord) {
		rec.ParentAgentID = &parent
		rec.Labels = map[string]string{ParentAgentIDLabel: parent}
	})
	const follow = "byspace.chief-follow-agent-id"
	adopt := func(actor, id, claimed string, want bool) {
		t.Helper()
		sink := &recordingSink{}
		srv.bindSinkAgentIdentity(sink, actor)
		srv.handleSessionMessage(context.Background(), sink, request(t, map[string]any{
			"type": "agent.update.request", "requestId": "follow", "agentId": id, "labels": map[string]string{follow: claimed},
		}))
		resp := lastSessionPayload[struct {
			Accepted bool
			Error    *string
		}](t, sink, "agent.update.response")
		if resp.Accepted != want || (resp.Error == nil) != want {
			t.Fatalf("adopting %s as %s: %+v", id, actor, resp)
		}
	}
	adopt("worker", "worker", main.ID, false)
	adopt(main.ID, main.ID, main.ID, false)
	adopt(main.ID, "missing", main.ID, false)
	adopt(main.ID, "worker", main.ID, true)
	adopt(main.ID, "worker", main.ID, true)
	adopt("worker", "worker", "", false)
	worker, err := store.New(srv.HomeDir()).GetAgent("worker")
	if err != nil || worker == nil || worker.Labels[follow] != main.ID || worker.Labels[ParentAgentIDLabel] != parent || worker.ParentAgentID == nil || *worker.ParentAgentID != parent {
		t.Fatalf("persisted worker = %+v, err = %v", worker, err)
	}
	detach := func(id string) {
		t.Helper()
		sink := &recordingSink{}
		srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
			"type": "agent.detach.request", "requestId": "detach", "agentId": id,
		}))
		if got := decodeLastSessionPayload(t, sink, "agent.detach.response"); got["accepted"] != true {
			t.Fatal(got)
		}
		info := deliveryRequest(t, srv, `{"type":"agent.get.request","agentId":"`+id+`","requestId":"inspect"}`, "agent.get.response")
		labels := info["agent"].(map[string]any)["labels"].(map[string]any)
		if labels[follow] != nil || labels[ParentAgentIDLabel] != nil {
			t.Fatalf("%s still followed: %v", id, labels)
		}
	}
	detach("worker")
	putAgent(t, srv, "independent", "project", "idle", nil)
	adopt(main.ID, "independent", main.ID, true)
	detach("independent")
}
