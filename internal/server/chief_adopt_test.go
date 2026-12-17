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
		"type": "import_agent_request", "requestId": "import", "providerId": "pi", "providerHandleId": file, "cwd": cwd,
		"labels": map[string]string{"byspace.chief-follow-agent-id": "chief", "role": "builder"},
	}))
	resp := lastSessionPayload[struct {
		Agent struct{ Labels map[string]string }
	}](t, sink, "status")
	if resp.Agent.Labels["role"] != "builder" || resp.Agent.Labels["byspace.chief-follow-agent-id"] != "" {
		t.Fatalf("imported labels = %v", resp.Agent.Labels)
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
			"type": "update_agent_request", "requestId": "follow", "agentId": id, "labels": map[string]string{follow: claimed},
		}))
		resp := lastSessionPayload[struct {
			Accepted bool
			Error    *string
		}](t, sink, "update_agent_response")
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
}
