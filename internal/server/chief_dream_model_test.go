package server

import (
	"testing"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

func chiefWorkspaceForModelTest(t *testing.T, srv *Server) *store.WorkspaceRecord {
	t.Helper()
	ws, err := srv.chief.homeWorkspace()
	if err != nil {
		t.Fatalf("load Home workspace: %v", err)
	}
	if ws == nil {
		t.Fatal("expected a Home workspace")
	}
	return ws
}

func recordModel(t *testing.T, rec store.AgentRecord) string {
	t.Helper()
	if rec.Config == nil || rec.Config.Model == nil {
		return ""
	}
	return *rec.Config.Model
}

// The Dream model override applies to the Dream run only: the throwaway Dream agent is built with
// the override, while every other Chief agent keeps the Chief model.
func TestChiefDreamModelOverrideAppliesToTheDreamAgentOnly(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{
		"model": "chief-model",
		"dream": map[string]any{"enabled": true, "intervalHours": 2, "modelOverride": "  dream-model-x  "},
	}})
	ws := chiefWorkspaceForModelTest(t, srv)

	dreamRec := srv.chief.newDreamAgentRecord(ws)
	if got := recordModel(t, dreamRec); got != "dream-model-x" {
		t.Fatalf("Dream agent model = %q, want dream-model-x", got)
	}
	if dreamRec.Labels[agentlabels.ChiefEphemeralSessionLabel] != "true" {
		t.Fatalf("Dream agent labels = %#v, want an ephemeral session", dreamRec.Labels)
	}

	other := srv.chief.buildChiefAgentRecord(ws, "profile test", nil)
	if got := recordModel(t, other); got != "chief-model" {
		t.Fatalf("the Dream override leaked into another Chief agent: %q", got)
	}

	cronRec := srv.chief.newEphemeralAgentRecord(ws, "")
	if got := recordModel(t, cronRec); got != "chief-model" {
		t.Fatalf("the Dream override leaked into a cron agent: %q", got)
	}
}

// Without an override the Dream agent runs on the Chief model.
func TestChiefDreamWithoutModelOverrideUsesTheChiefModel(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{
		"model": "chief-model",
		"dream": map[string]any{"enabled": true, "intervalHours": 2, "modelOverride": "   "},
	}})
	ws := chiefWorkspaceForModelTest(t, srv)

	if got := recordModel(t, srv.chief.newDreamAgentRecord(ws)); got != "chief-model" {
		t.Fatalf("Dream agent model = %q, want chief-model", got)
	}
}
