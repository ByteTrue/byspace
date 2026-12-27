package server

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestScopedModesDerivedNativeCreateProfileAndSnapshots(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	home := t.TempDir()
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{
		"providers":     map[string]any{"scoped-claude": map[string]any{"extends": "claude", "command": []any{binary}, "env": map[string]any{"BYSPACE_CLAUDE_CAPTURE": filepath.Join(home, "wire.jsonl")}}},
		"agentProfiles": map[string]any{"Plan": map[string]any{"provider": "scoped-claude", "modeId": "plan"}},
	}); err != nil {
		t.Fatal(err)
	}
	srv := newAgentCreateTestServerAt(t, home)
	cwd := t.TempDir()
	want := providers.GetProviderSpec("claude").Modes
	for _, req := range []map[string]any{
		{"requestId": "direct", "config": map[string]any{"provider": "scoped-claude", "cwd": cwd, "modeId": "plan"}},
		{"requestId": "profile", "agentProfile": "Plan", "config": map[string]any{"cwd": cwd}},
	} {
		rec := createTestAgent(t, srv, req)
		if rec.Config.ModeID == nil || *rec.Config.ModeID != "plan" {
			t.Fatalf("stored mode = %+v", rec.Config)
		}
		requireScopedSnapshot(t, srv, rec, want)
		reopened, err := store.New(home).GetAgent(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		requireScopedSnapshot(t, newAgentCreateTestServerAt(t, home), *reopened, want)
	}
	operator := createTestAgent(t, srv, map[string]any{"config": map[string]any{"provider": "scoped-claude", "cwd": cwd, "modeId": "bypassPermissions"}})
	if operator.Config.ModeID == nil || *operator.Config.ModeID != "bypassPermissions" {
		t.Fatal("explicit operator mode was changed")
	}
}

func scopedACPServer(t *testing.T) *Server {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../agent/providers/testdata/scoped-modes.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"extends": "acp", "command": []any{node, script}}
	spec, command, argv, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: "scoped-acp", ProviderConfig: config})
	if err != nil || spec.Protocol != "acp" || command != node || !reflect.DeepEqual(argv, []string{node, script}) {
		t.Fatalf("unsafe scoped-mode fixture: %q %v %v", command, argv, err)
	}
	home := t.TempDir()
	for _, key := range []string{"GH_CONFIG_DIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME", "OPENCODE_CONFIG_DIR", "MUSE_CONFIG_DIR", "OMP_CONFIG_DIR"} {
		root := filepath.Join(home, key)
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, root)
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "")
	}
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"scoped-acp": config}}); err != nil {
		t.Fatal(err)
	}
	return newAgentCreateTestServerAt(t, home)
}

func writeScopedInventory(t *testing.T, cwd, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cwd, "modes.json"), []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireScopedSnapshot(t *testing.T, srv *Server, rec store.AgentRecord, want []providers.ModeDefinition) {
	t.Helper()
	if got := srv.buildAgentSnapshotPayload(rec)["availableModes"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot modes = %+v; want %+v", got, want)
	}
}

func scopedListModes(t *testing.T, srv *Server, cwd string) []providers.ModeDefinition {
	t.Helper()
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.modes.list.request", "requestId": "modes", "provider": "scoped-acp", "cwd": cwd}))
	response := lastSessionPayload[struct {
		Modes []providers.ModeDefinition
		Error *string
	}](t, sink, "provider.modes.list.response")
	if response.Error != nil {
		t.Fatal(*response.Error)
	}
	return response.Modes
}

func TestScopedModesACPEmptyInventoryRejectsExplicitMode(t *testing.T) {
	srv := scopedACPServer(t)
	cwd := t.TempDir()
	writeScopedInventory(t, cwd, `{"modes":[]}`)
	// A successful native session with no modes is not the generic ACP "agent" mode.
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, request(t, map[string]any{"config": map[string]any{"provider": "scoped-acp", "cwd": cwd, "modeId": "agent"}}))
	response := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if response.Status != "agent_create_failed" || !strings.Contains(response.Error, "Available modes: (none)") {
		t.Fatalf("response = %+v", response)
	}
	rec := createTestAgent(t, srv, map[string]any{"config": map[string]any{"provider": "scoped-acp", "cwd": cwd}})
	requireScopedSnapshot(t, srv, rec, []providers.ModeDefinition{})
}

func TestScopedModesACPWorkspaceCreateProfileSnapshotAndSchedule(t *testing.T) {
	srv := scopedACPServer(t)
	a, b := t.TempDir(), t.TempDir()
	writeScopedInventory(t, a, `{"modes":[{"id":"review-a","name":"Review A"}]}`)
	writeScopedInventory(t, b, `{"modes":[{"id":"review-b","name":"Review B"}]}`)
	for _, tc := range []struct{ cwd, id, label string }{{a, "review-a", "Review A"}, {b, "review-b", "Review B"}} {
		want := []providers.ModeDefinition{{ID: tc.id, Label: tc.label}}
		if got := scopedListModes(t, srv, tc.cwd); !reflect.DeepEqual(got, want) {
			t.Fatalf("list modes = %+v", got)
		}
		srv.store.SaveDaemonConfig(map[string]any{"agentProfiles": map[string]any{"Review": map[string]any{"provider": "scoped-acp", "modeId": tc.id}}})
		rec := createTestAgent(t, srv, map[string]any{"agentProfile": "Review", "config": map[string]any{"cwd": tc.cwd}})
		requireScopedSnapshot(t, srv, rec, want)
		direct := createTestAgent(t, srv, map[string]any{"config": map[string]any{"cwd": tc.cwd, "provider": "scoped-acp", "modeId": tc.id}})
		requireScopedSnapshot(t, srv, direct, want)
		restored := newAgentCreateTestServerAt(t, srv.homeDir)
		requireScopedSnapshot(t, restored, direct, want)
		ws := srv.findWorkspaceRecord(rec.WorkspaceID)
		mp, err := srv.startScheduledAgent(schedule.StoredSchedule{ID: "scoped", Prompt: ""}, "run", schedule.TargetConfig{Provider: "scoped-acp", ModeID: tc.id}, *ws)
		if err != nil {
			t.Fatal(err)
		}
		if got := mp.recordSnapshot().Config.ModeID; got == nil || *got != tc.id {
			t.Fatalf("schedule mode = %v", got)
		}
	}
	// Same adapter, different checkout: the parent's mode is not portable.
	var parent store.AgentRecord
	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range agents {
		if rec.Cwd == a {
			parent = rec
			break
		}
	}
	before, err := os.ReadFile(filepath.Join(b, "launches.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, request(t, map[string]any{"callerAgentId": parent.ID, "config": map[string]any{"cwd": b, "provider": "scoped-acp"}}))
	response := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if response.Status != "agent_create_failed" || !strings.Contains(response.Error, "Available modes: review-b") {
		t.Fatalf("cross-workspace inherit = %+v", response)
	}
	after, err := os.ReadFile(filepath.Join(b, "launches.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("invalid inherited mode launched a session")
	}
}

func TestScopedModesMetadataAndUnattendedSchedule(t *testing.T) {
	srv := scopedACPServer(t)
	cwd := t.TempDir()
	writeScopedInventory(t, cwd, `{"modes":[{"id":"review","name":"Review","colorTier":"planning","permissionTier":"planning"},{"id":"unattended","name":"Unattended","icon":"ShieldOff","colorTier":"dangerous","permissionTier":"dangerous","isUnattended":true}]}`)
	modes := scopedListModes(t, srv, cwd)
	if len(modes) != 2 || modes[0].ColorTier != "planning" || modes[1].ColorTier != "dangerous" || !modes[1].IsUnattended || modes[1].Icon != "ShieldOff" {
		t.Fatalf("native metadata lost: %+v", modes)
	}
	_, ws, err := srv.createWorkspaceForDirectory(cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startScheduledAgent(schedule.StoredSchedule{ID: "metadata"}, "run", schedule.TargetConfig{Provider: "scoped-acp"}, ws)
	if err != nil {
		t.Fatal(err)
	}
	if got := mp.recordSnapshot().Config.ModeID; got == nil || *got != "unattended" {
		t.Fatalf("schedule did not select advertised unattended mode: %v", got)
	}
}

func TestScopedModesConstrainedCallerCannotElevateThroughProfile(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	srv.store.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{"scoped-claude": map[string]any{"extends": "claude", "command": []any{filepath.Join(t.TempDir(), "must-not-launch")}}},
		"agentProfiles": map[string]any{
			"Edit":   map[string]any{"provider": "scoped-claude", "modeId": "acceptEdits"},
			"Bypass": map[string]any{"provider": "scoped-claude", "modeId": "bypassPermissions"},
		},
	})
	cwd := t.TempDir()
	plan := "plan"
	if err := srv.store.UpsertAgent(store.AgentRecord{ID: "parent", Provider: "scoped-claude", Cwd: cwd, Config: &store.AgentConfig{ModeID: &plan}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ profile, message string }{{"Edit", "more permissive"}, {"Bypass", "unattended"}} {
		sink := &recordingSink{}
		srv.handleCreateAgent(t.Context(), sink, request(t, map[string]any{"callerAgentId": "parent", "agentProfile": tc.profile, "config": map[string]any{"cwd": cwd}}))
		response := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
		if response.Status != "agent_create_failed" || !strings.Contains(response.Error, tc.message) {
			t.Fatalf("profile %s elevated caller: %+v", tc.profile, response)
		}
	}
}

func TestScopedModesOptionalProfilesAndLiveCatalog(t *testing.T) {
	script, err := filepath.Abs("../../web/e2e/fixtures/optional-provider-workflows.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider, mode, other string
		modeCount             int
	}{
		{"hermes", "full-access", "ask", 4},
		{"mistral-vibe", "auto-approve", "ask", 4},
		{"fx", "", "", 0},
		{"hoplite", "", "", 0},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			srv := newAgentCreateTestServer(t)
			cwd := t.TempDir()
			config := map[string]any{"extends": "acp", "command": []any{"node", script, tc.provider, filepath.Join(cwd, "native.jsonl")}}
			srv.store.SaveDaemonConfig(map[string]any{
				"providers":     map[string]any{tc.provider: config},
				"agentProfiles": map[string]any{"Native": map[string]any{"provider": tc.provider, "modeId": tc.mode}},
			})
			for _, profile := range []bool{false, true} {
				req := map[string]any{"config": map[string]any{"provider": tc.provider, "cwd": cwd}}
				if tc.mode != "" {
					req["config"].(map[string]any)["modeId"] = tc.mode
				}
				if profile {
					req = map[string]any{"agentProfile": "Native", "config": map[string]any{"cwd": cwd}}
				}
				rec := createTestAgent(t, srv, req)
				payload := srv.buildAgentSnapshotPayload(rec)
				modes := payload["availableModes"].([]providers.ModeDefinition)
				if len(modes) != tc.modeCount {
					t.Fatalf("live modes = %+v", modes)
				}
				if tc.mode != "" {
					if rec.Config.ModeID == nil || *rec.Config.ModeID != tc.mode {
						t.Fatalf("profile=%v config=%+v", profile, rec.Config)
					}
					sink := &recordingSink{}
					srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "modeId": tc.other}))
					if got := responsePayload(t, sink); got["accepted"] != true {
						t.Fatalf("live mode = %+v", got)
					}
				}
			}
			// Explicit empty inventories reject the generic ACP placeholder rather than treating it as unknown.
			if tc.modeCount == 0 {
				sink := &recordingSink{}
				srv.handleCreateAgent(t.Context(), sink, request(t, map[string]any{"launchSelection": map[string]any{"provider": tc.provider, "modeId": "agent"}, "config": map[string]any{"cwd": cwd}}))
				response := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
				if response.Status != "agent_create_failed" || !strings.Contains(response.Error, "(none)") {
					t.Fatalf("modeless profile validation = %+v", response)
				}
			}
		})
	}
}

func TestScopedModesWarmupDoesNotReuseAnotherACPWorkspace(t *testing.T) {
	srv := scopedACPServer(t)
	a, b := t.TempDir(), t.TempDir()
	writeScopedInventory(t, a, `{"modes":[{"id":"review-a","name":"Review A"}]}`)
	writeScopedInventory(t, b, `{"modes":[{"id":"review-b","name":"Review B"}]}`)
	for _, cwd := range []string{a, b} {
		srv.rebuildProviderCatalog(t.Context(), srv.store.LoadDaemonConfig(), cwd, []string{"scoped-acp"}, catalogRefreshWarmup)
	}
	want := []providers.ModeDefinition{{ID: "review-b", Label: "Review B"}}
	if got := scopedListModes(t, srv, b); !reflect.DeepEqual(got, want) {
		t.Fatalf("warmup borrowed another workspace's modes: %+v", got)
	}
}

func TestScopedModesRejectInvalidConfiguredCommand(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"invalid-native": map[string]any{"extends": "claude", "command": []any{"fixture", "private-argument", ""}},
	}}); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.modes.list.request", "provider": "invalid-native", "cwd": t.TempDir()}))
	response := lastSessionPayload[map[string]any](t, sink, "provider.modes.list.response")
	message, _ := response["error"].(string)
	if !strings.Contains(message, "command[2]") || strings.Contains(message, "private-argument") {
		t.Fatalf("invalid command not preserved as a redacted mode error: %+v", response)
	}
	if _, exists := response["modes"]; exists {
		t.Fatalf("invalid adapter advertised modes: %+v", response)
	}
}

func TestScopedModesReadsDoNotDiscoverAndInvalidationDropsInventory(t *testing.T) {
	srv := scopedACPServer(t)
	a, b := t.TempDir(), t.TempDir()
	writeScopedInventory(t, a, `{"modes":[{"id":"review-a","name":"Review A"}]}`)
	writeScopedInventory(t, b, `{"modes":[{"id":"review-b","name":"Review B"}]}`)
	scopedListModes(t, srv, a)
	// A host scope never picks the most recently observed workspace's modes.
	for _, cwd := range []string{b, ""} {
		requireScopedSnapshot(t, srv, store.AgentRecord{Provider: "scoped-acp", Cwd: cwd}, []providers.ModeDefinition{})
	}
	if _, err := os.Stat(filepath.Join(b, "launches.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("snapshot launched provider: %v", err)
	}
	srv.invalidateProviderCatalogs()
	requireScopedSnapshot(t, srv, store.AgentRecord{Provider: "scoped-acp", Cwd: a}, []providers.ModeDefinition{})
	writeScopedInventory(t, a, `{"error":"fixture catalog refused"}`)
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, request(t, map[string]any{"config": map[string]any{"provider": "scoped-acp", "cwd": a, "modeId": "review-a"}}))
	response := lastSessionPayload[struct{ Status, Error string }](t, sink, "agent.create.response")
	if response.Status != "agent_create_failed" || !strings.Contains(response.Error, "fixture catalog refused") {
		t.Fatalf("native error = %+v", response)
	}
	listSink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), listSink, request(t, map[string]any{"type": "provider.modes.list.request", "provider": "scoped-acp", "cwd": a}))
	listed := lastSessionPayload[map[string]any](t, listSink, "provider.modes.list.response")
	if message, ok := listed["error"].(string); !ok || !strings.Contains(message, "fixture catalog refused") {
		t.Fatalf("lost list error: %+v", listed)
	}
	if _, present := listed["modes"]; present {
		t.Fatalf("unknown modes must be omitted, not an empty or null inventory: %+v", listed)
	}
}
