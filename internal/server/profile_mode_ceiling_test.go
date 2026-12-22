package server

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestProfileModeCeilingAllowsDirectExplicitModeFromConstrainedParent(t *testing.T) {
	for _, tc := range []struct {
		name, provider string
		mode           *string
	}{
		{"pi-no-mode", "pi", nil},
		{"mock-default-mode", "mock", nil},
		{"mock-safe-mode", "mock", strPtr(providers.MockApprovalModeID)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAgentCreateTestServer(t)
			cwd := t.TempDir()
			var cfg *store.AgentConfig
			if tc.mode != nil {
				cfg = &store.AgentConfig{ModeID: tc.mode}
			}
			if err := srv.store.UpsertAgent(store.AgentRecord{ID: "parent", Provider: tc.provider, Cwd: cwd, LastStatus: "idle", Config: cfg}); err != nil {
				t.Fatal(err)
			}
			rec := createTestAgent(t, srv, map[string]any{
				"callerAgentId": "parent",
				"config":        map[string]any{"provider": "mock", "cwd": cwd, "modeId": providers.MockModeID},
			})
			if rec.Config == nil || rec.Config.ModeID == nil || *rec.Config.ModeID != providers.MockModeID {
				t.Fatalf("direct explicit mode changed: %+v", rec.Config)
			}
		})
	}
}

func TestProfileModeCeilingAllowsSafeProfileFromDefaultCaller(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	srv.store.SaveDaemonConfig(map[string]any{"agentProfiles": map[string]any{
		"Approval": map[string]any{"provider": "mock", "modeId": providers.MockApprovalModeID},
	}})
	cwd := t.TempDir()
	if err := srv.store.UpsertAgent(store.AgentRecord{ID: "parent", Provider: "mock", Cwd: cwd, LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	rec := createTestAgent(t, srv, map[string]any{
		"callerAgentId": "parent",
		"agentProfile":  "Approval",
		"config":        map[string]any{"cwd": cwd},
	})
	if rec.Config == nil || rec.Config.ModeID == nil || *rec.Config.ModeID != providers.MockApprovalModeID {
		t.Fatalf("safe profile from default caller was changed: %+v", rec.Config)
	}
}

func TestProfileModeCeilingDefaultCallerDoesNotInferUnattended(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	srv.store.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{"scoped-claude": map[string]any{"extends": "claude", "command": []any{filepath.Join(t.TempDir(), "must-not-launch")}}},
		"agentProfiles": map[string]any{
			"Bypass": map[string]any{"provider": "scoped-claude", "modeId": "bypassPermissions"},
		},
	})
	cwd := t.TempDir()
	// mock's default load-test is dangerous-tier but not unattended; the nil caller
	// mode must not be inferred as unattended from the default's privilege tier.
	if err := srv.store.UpsertAgent(store.AgentRecord{ID: "parent", Provider: "mock", Cwd: cwd, LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, request(t, map[string]any{
		"callerAgentId": "parent",
		"agentProfile":  "Bypass",
		"config":        map[string]any{"cwd": cwd},
	}))
	response := lastSessionPayload[struct{ Status, Error string }](t, sink, "status")
	if response.Status != "agent_create_failed" || !strings.Contains(response.Error, "unattended") {
		t.Fatalf("default caller inferred unattended authority: %+v", response)
	}
}

func TestProfileCallerModeRankClassifiesDefaultWithoutUnattendedInference(t *testing.T) {
	modes := []providers.ModeDefinition{
		{ID: "default-open", PermissionTier: "dangerous", ColorTier: "dangerous", IsUnattended: true},
		{ID: "permission-wins", PermissionTier: "planning", ColorTier: "dangerous"},
		{ID: "moderate", ColorTier: "moderate"},
		{ID: "unknown", ColorTier: "custom"},
	}
	for _, tc := range []struct {
		name              string
		mode, defaultMode *string
		want              int
	}{
		{"unattended default rejected", nil, strPtr("default-open"), 0},
		{"non-unattended default classified", nil, strPtr("moderate"), 3},
		{"recorded mode wins", strPtr("permission-wins"), strPtr("default-open"), 1},
		{"unknown default", nil, strPtr("missing"), 0},
		{"unknown tier", strPtr("unknown"), nil, 0},
		{"missing default", nil, nil, 0},
	} {
		if got := profileCallerModeRank(modes, tc.mode, tc.defaultMode); got != tc.want {
			t.Fatalf("%s: rank = %d; want %d", tc.name, got, tc.want)
		}
	}
}
