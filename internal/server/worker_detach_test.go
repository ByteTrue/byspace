package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestWorkerDetachSurvivesLatePersistence(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	parent := "parent"
	putAgent(t, srv, parent, "ws", "idle", nil)
	putAgent(t, srv, "worker", "ws", "running", func(r *store.AgentRecord) {
		r.ParentAgentID = &parent
		r.Labels = map[string]string{ParentAgentIDLabel: parent, OpenAgentTabLabelPrefix + "user": "true"}
	})
	// A provider finishing a turn can already hold a copy when the user detaches.
	late, err := srv.Store().GetAgent("worker")
	if err != nil || late == nil {
		t.Fatal(err)
	}
	got := deliveryRequest(t, srv, `{"type":"agent.detach.request","agentId":"worker","requestId":"detach"}`, "agent.detach.response")
	if got["accepted"] != true {
		t.Fatal(got)
	}
	late.LastStatus = "idle"
	if err := srv.Store().UpsertAgent(*late); err != nil {
		t.Fatal(err)
	}
	info := deliveryRequest(t, srv, `{"type":"fetch_agent_request","agentId":"worker","requestId":"inspect"}`, "fetch_agent_response")
	agent := info["agent"].(map[string]any)
	labels := agent["labels"].(map[string]any)
	if labels[ParentAgentIDLabel] != nil || labels[OpenAgentTabLabelPrefix+"user"] != nil || agent["status"] != "idle" {
		t.Fatalf("late update undid detach: %v", labels)
	}
}
