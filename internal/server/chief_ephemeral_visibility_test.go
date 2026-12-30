package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

// A Chief throwaway turn — the archiver, a Dream run, a temporary task — is a real agent record so
// that the provider can enforce its tool policy, but it is not a conversation: it exists for one
// turn and is deleted afterwards. A client that learns about one opens a tab for a session the
// user never started, and the tab is left asking for the timeline of an agent that is already gone.
func throwawayChiefRecord(id, workspaceID, lastStatus string) store.AgentRecord {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return store.AgentRecord{
		ID:             id,
		Provider:       "pi",
		Cwd:            "/chief",
		WorkspaceID:    workspaceID,
		CreatedAt:      now,
		UpdatedAt:      now,
		LastActivityAt: now,
		LastStatus:     lastStatus,
		Labels:         map[string]string{agentlabels.ChiefEphemeralSessionLabel: "true"},
	}
}

func ordinaryAgentRecord(id, workspaceID, lastStatus string) store.AgentRecord {
	rec := throwawayChiefRecord(id, workspaceID, lastStatus)
	rec.Labels = map[string]string{}
	return rec
}

func throwawayVisibilityServer(t *testing.T) (*Server, *recordingSink) {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	srv.markDirectorySubscribed(sink, true, true)
	return srv, sink
}

type fetchAgentsTestResponse struct {
	RequestID string `json:"requestId"`
	Entries   []struct {
		Agent struct {
			ID string `json:"id"`
		} `json:"agent"`
	} `json:"entries"`
}

func TestFetchAgentsHidesThrowawayChiefTurns(t *testing.T) {
	srv, sink := throwawayVisibilityServer(t)
	visible := ordinaryAgentRecord("agt_visible", "ws_chief", "idle")
	hidden := throwawayChiefRecord("agt_archiver", "ws_chief", "running")
	if err := srv.store.UpsertAgent(visible); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(hidden); err != nil {
		t.Fatal(err)
	}

	srv.handleFetchAgents(context.Background(), sink, "agent.list.request", json.RawMessage(`{"requestId":"r1"}`))

	response := lastSessionPayload[fetchAgentsTestResponse](t, sink, "agent.list.response")
	ids := make([]string, 0, len(response.Entries))
	for _, entry := range response.Entries {
		ids = append(ids, entry.Agent.ID)
	}
	if len(ids) != 1 || ids[0] != visible.ID {
		t.Fatalf("entries = %v, want only %s", ids, visible.ID)
	}
}

func TestBroadcastAgentUpdateSkipsThrowawayChiefTurns(t *testing.T) {
	srv, sink := throwawayVisibilityServer(t)
	hidden := throwawayChiefRecord("agt_archiver", "ws_chief", "running")
	visible := ordinaryAgentRecord("agt_visible", "ws_chief", "idle")

	srv.broadcastAgentUpdate(hidden)
	if hasBroadcastFrameMatching(sink, "agent_update", hidden.ID) {
		t.Fatal("a throwaway Chief turn was announced to clients")
	}

	srv.broadcastAgentUpdate(visible)
	if !hasBroadcastFrameMatching(sink, "agent_update", visible.ID) {
		t.Fatal("an ordinary agent update was not announced")
	}
}

func TestDiscardCreatedAgentTellsClientsToDropTheRow(t *testing.T) {
	srv, sink := throwawayVisibilityServer(t)
	visible := ordinaryAgentRecord("agt_visible", "ws_chief", "running")
	if err := srv.store.UpsertAgent(visible); err != nil {
		t.Fatal(err)
	}

	srv.discardCreatedAgent(nil, visible.ID)

	payload := lastSessionPayload[map[string]any](t, sink, "agent_update")
	if payload["kind"] != "remove" || payload["agentId"] != visible.ID {
		t.Fatalf("payload = %+v, want a removal of %s", payload, visible.ID)
	}
	if rec, _ := srv.store.GetAgent(visible.ID); rec != nil {
		t.Fatalf("the record survived the discard: %+v", rec)
	}
}

func TestWorkspaceStatusIgnoresThrowawayChiefTurns(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	hidden := throwawayChiefRecord("agt_archiver", "ws_chief", "running")
	visible := ordinaryAgentRecord("agt_visible", "ws_other", "running")
	if err := srv.store.UpsertAgent(hidden); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(visible); err != nil {
		t.Fatal(err)
	}

	buckets, _, _ := srv.computeWorkspaceStatusState()
	if bucket, ok := buckets[hidden.WorkspaceID]; ok {
		t.Fatalf("workspace %s bucket = %q, want a throwaway turn to leave none", hidden.WorkspaceID, bucket)
	}
	if buckets[visible.WorkspaceID] != bucketRunning {
		t.Fatalf("workspace %s bucket = %q, want %q", visible.WorkspaceID, buckets[visible.WorkspaceID], bucketRunning)
	}
}

func TestWorkspaceAttentionIgnoresThrowawayChiefTurns(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	hidden := throwawayChiefRecord("agt_archiver", "ws_chief", "idle")
	if err := srv.store.UpsertAgent(hidden); err != nil {
		t.Fatal(err)
	}

	if got, err := srv.workspaceAttentionCandidates(hidden.WorkspaceID); err != nil || len(got) != 0 {
		t.Fatalf("attention candidates = %+v, want none", got)
	}
	if rec, ok, err := srv.firstMarkableAgent(hidden.WorkspaceID); err != nil {
		t.Fatal(err)
	} else if ok {
		t.Fatalf("mark-unread picked %s, want no throwaway turn", rec.ID)
	}
}
