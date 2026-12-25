package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

type snapshotCapabilitySession struct {
	*providers.MockSession
	caps sdk.AgentCapabilities
}

func (s *snapshotCapabilitySession) Capabilities() sdk.AgentCapabilities { return s.caps }

func TestAgentCapabilitySnapshotSurvivesUnloadAndRestore(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("GH_CONFIG_DIR", t.TempDir())
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "")
	}
	home := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"snapshot-fixture": map[string]any{"extends": "acp", "command": []any{"not-launched"}},
	}}); err != nil {
		t.Fatal(err)
	}
	// The launch boundary is controlled in-process: no provider binary or catalog is contacted.
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		return &snapshotCapabilitySession{MockSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), caps: sdk.AgentCapabilities{SupportsStreaming: true, CanCancel: true}}, nil
	}
	rec := store.AgentRecord{ID: "capability-restore", Provider: "snapshot-fixture", Cwd: t.TempDir(), LastStatus: "idle"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	active := srv.buildAgentSnapshotPayload(mp.recordSnapshot())["capabilities"]
	if err := srv.syncPiPersistenceChecked(mp); err != nil {
		t.Fatal(err)
	}
	persisted, err := store.New(home).GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	delete(srv.agents, rec.ID)
	srv.mu.Unlock()
	defer mp.session.Close()
	restored := srv.buildAgentSnapshotPayload(*persisted)["capabilities"]
	if !reflect.DeepEqual(active, restored) {
		t.Fatalf("restored=%#v active=%#v", restored, active)
	}
	caps := restored.(map[string]any)
	if caps["canSelectModel"] != false || caps["supportsSessionPersistence"] != false {
		t.Fatalf("explicit negatives lost: %#v", caps)
	}
	archived := "2026-01-01T00:00:00Z"
	persisted.ArchivedAt = &archived
	if got := srv.buildAgentSnapshotPayload(*persisted)["capabilities"]; !reflect.DeepEqual(got, active) {
		t.Fatalf("archive changed support: %#v", got)
	}
	// Changing a configured adapter invalidates the observation, without launching it.
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		rec.Provider: map[string]any{"extends": "acp", "command": []any{"not-launched"}, "enabled": false},
	}}); err != nil {
		t.Fatal(err)
	}
	changed := srv.buildAgentSnapshotPayload(*persisted)["capabilities"].(map[string]any)
	if changed["supportsRewindConversation"] != false {
		t.Fatalf("stale rewind observation reused: %#v", changed)
	}
	persisted.Provider = "new-provider"
	if changed := srv.buildAgentSnapshotPayload(*persisted)["capabilities"].(map[string]any); changed["supportsRewindConversation"] != false {
		t.Fatalf("switched provider inherited old support: %#v", changed)
	}
}

func TestNegotiatedCapabilityWireRoundTrip(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the controlled ACP peer")
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := filepath.Abs("../agent/providers/testdata/capability-snapshots.cjs")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fixture); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, key := range []string{"GH_CONFIG_DIR", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "XDG_CONFIG_HOME", "OPENCODE_CONFIG_DIR", "MUSE_CONFIG_DIR", "OMP_CONFIG_DIR"} {
		dir := filepath.Join(root, key)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, dir)
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "")
	}
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	log := filepath.Join(root, "requests.jsonl")
	t.Setenv("CAPABILITY_FIXTURE_LOG", log)
	config := map[string]any{"extends": "acp", "command": []any{node, fixture}}
	// Verify the effective argv before either saving configuration or constructing a server.
	spec, command, args, err := providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: "claude", ProviderConfig: config})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Protocol != "acp" || command != node || !slices.Equal(args, []string{node, fixture}) {
		t.Fatalf("unsafe fixture launch: %s %q %v", spec.Protocol, command, args)
	}
	home := filepath.Join(root, "home")
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"claude": config}}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rec := store.AgentRecord{ID: "negotiated", Provider: "claude", Cwd: root, LastStatus: "idle"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	cold := srv.buildAgentSnapshotPayload(rec)["capabilities"].(map[string]any)
	if cold["canSelectModel"] != false || cold["supportsRewindConversation"] != false {
		t.Fatalf("cold ACP promises native controls: %#v", cold)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("snapshot launched a peer: %v", err)
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	active := srv.buildAgentSnapshotPayload(mp.recordSnapshot())
	caps := active["capabilities"].(map[string]any)
	for _, flag := range []string{"canSelectModel", "canSelectThinking", "supportsDynamicModes", "supportsSessionListing", "supportsHistoryImport"} {
		if caps[flag] != true {
			t.Fatalf("negotiated %s missing: %#v", flag, caps)
		}
	}
	if caps["supportsRewindBoth"] != false || caps["supportsImages"] != false {
		t.Fatalf("unsupported capability advertised: %#v", caps)
	}
	if len(active["availableModes"].([]providers.ModeDefinition)) != 2 {
		t.Fatalf("modes = %#v", active["availableModes"])
	}
	if _, err := mp.session.SetModel(ctx, "claude", "fixture-b"); err != nil {
		t.Fatal(err)
	}
	if err := mp.session.SetThinkingLevel(ctx, "high"); err != nil {
		t.Fatal(err)
	}
	if err := mp.session.Prompt(ctx, "first prompt", nil); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool { return mp.session.Status() == "idle" }, "first controlled prompt settles")
	if err := srv.syncPiPersistenceChecked(mp); err != nil {
		t.Fatal(err)
	}
	persisted, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	delete(srv.agents, rec.ID)
	srv.mu.Unlock()
	if err := mp.session.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		unloaded := srv.buildAgentSnapshotPayload(*persisted)
		if !reflect.DeepEqual(caps, unloaded["capabilities"]) || !reflect.DeepEqual(active["availableModes"], unloaded["availableModes"]) {
			t.Fatalf("unloaded contract changed: %#v", unloaded)
		}
	}
	after, _ := os.ReadFile(log)
	if string(after) != string(before) {
		t.Fatal("unloaded snapshot contacted a provider")
	}
	resumed, err := srv.startOrGetPiAgent(*persisted)
	if err != nil {
		t.Fatal(err)
	}
	if err := resumed.session.Prompt(ctx, "next prompt", nil); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		requests, _ := os.ReadFile(log)
		return strings.Contains(string(requests), "next prompt")
	}, "resumed peer receives the next prompt")
	requests, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(requests), `"method":"session/load"`) || !strings.Contains(string(requests), "next prompt") {
		t.Fatalf("missing native resume or next prompt: %s", requests)
	}
	waitForCondition(t, 5*time.Second, func() bool { return resumed.session.Status() == "idle" }, "resumed prompt settles")
	srv.mu.Lock()
	delete(srv.agents, rec.ID)
	srv.mu.Unlock()
	if err := resumed.session.Close(); err != nil {
		t.Fatal(err)
	}
	config["command"] = []any{node, fixture, "disabled"}
	spec, command, args, err = providers.ProviderCommandForLaunch(providers.LaunchConfig{Provider: "claude", ProviderConfig: config})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Protocol != "acp" || command != node || !slices.Equal(args, []string{node, fixture, "disabled"}) {
		t.Fatalf("unsafe replacement fixture launch: %s %q %v", spec.Protocol, command, args)
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"claude": config}}); err != nil {
		t.Fatal(err)
	}
	cold = srv.buildAgentSnapshotPayload(*persisted)["capabilities"].(map[string]any)
	if cold["canSelectModel"] != false {
		t.Fatalf("changed adapter reused old negotiation: %#v", cold)
	}
	disabled, err := srv.startOrGetPiAgent(*persisted)
	if err != nil {
		t.Fatal(err)
	}
	disabledSnapshot := srv.buildAgentSnapshotPayload(disabled.recordSnapshot())
	disabledCaps := disabledSnapshot["capabilities"].(map[string]any)
	if disabledCaps["canSelectModel"] != false || disabledCaps["canSelectThinking"] != false || disabledCaps["supportsDynamicModes"] != false {
		t.Fatalf("new negotiation failed to clear support: %#v", disabledCaps)
	}
	if len(disabledSnapshot["availableModes"].([]providers.ModeDefinition)) != 0 {
		t.Fatal("explicit empty mode inventory was replaced")
	}
	if err := srv.syncPiPersistenceChecked(disabled); err != nil {
		t.Fatal(err)
	}
	disabledRecord, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	delete(srv.agents, rec.ID)
	srv.mu.Unlock()
	if err := disabled.session.Close(); err != nil {
		t.Fatal(err)
	}
	if snapshot := srv.buildAgentSnapshotPayload(*disabledRecord); !reflect.DeepEqual(snapshot["capabilities"], disabledCaps) {
		t.Fatalf("unload resurrected disabled controls: %#v", snapshot)
	}
}

func TestCapabilitySnapshotInvalidatedByLauncherReplacement(t *testing.T) {
	root := t.TempDir()
	launcher := filepath.Join(root, "controlled-launcher")
	if err := os.WriteFile(launcher, []byte("first fixture version"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: store.New(filepath.Join(root, "home"))}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"fixture": map[string]any{"extends": "acp", "command": []any{launcher}, "enabled": false},
	}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{Provider: "fixture", Cwd: root}
	observed := srv.agentCapabilities(rec, nil)
	observed.Capabilities.CanSelectModel = true
	rec.CapabilitySnapshot = &observed
	if caps := srv.agentCapabilities(rec, nil); !caps.Capabilities.CanSelectModel {
		t.Fatal("unchanged launcher discarded observation")
	}
	if err := os.WriteFile(launcher, []byte("second fixture version with changed protocol"), 0o600); err != nil {
		t.Fatal(err)
	}
	if caps := srv.agentCapabilities(rec, nil); caps.Capabilities.CanSelectModel {
		t.Fatal("replaced launcher inherited old negotiation")
	}
}

type snapshotModeSession struct {
	providers.ManagedSession
	modes []providers.ModeDefinition
}

func (s *snapshotModeSession) Capabilities() sdk.AgentCapabilities {
	return sdk.AgentCapabilities{SupportsDynamicModes: true}
}
func (s *snapshotModeSession) AvailableModes() []providers.ModeDefinition { return s.modes }

func TestLiveModeObservationOutranksEditedAdapterAndCanBecomeEmpty(t *testing.T) {
	root := t.TempDir()
	srv := &Server{store: store.New(root), homeDir: root}
	const provider = "changing-mode-provider"
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		provider: map[string]any{"extends": "acp", "command": []any{"not-launched"}},
	}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{Provider: provider, Cwd: root}
	session := &snapshotModeSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: root}), modes: []providers.ModeDefinition{{ID: "bypassPermissions", Label: "Constrained", ColorTier: "safe"}}}
	defer session.Close()
	observed := srv.agentCapabilities(rec, session)
	rec.CapabilitySnapshot = &observed
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		provider: map[string]any{"extends": "claude", "command": []any{"not-launched"}},
	}}); err != nil {
		t.Fatal(err)
	}
	session.modes = []providers.ModeDefinition{{ID: "bypassPermissions", Label: "Constrained"}}
	live := srv.agentCapabilities(rec, session)
	if len(live.Modes) != 1 || live.Modes[0].ColorTier != "safe" || live.Modes[0].IsUnattended {
		t.Fatalf("new adapter metadata altered the running session: %#v", live.Modes)
	}
	session.modes = []providers.ModeDefinition{}
	live = srv.agentCapabilities(rec, session)
	if len(live.Modes) != 0 || live.Capabilities.SupportsDynamicModes {
		t.Fatalf("explicit empty live inventory retained old modes: %#v", live)
	}
}

func TestUnknownObservedModeInventoryCanUseLaterScopedCatalog(t *testing.T) {
	root := t.TempDir()
	srv := &Server{store: store.New(root), homeDir: root, providerCatalogCacheLoaded: true, providerCatalogs: make(map[string]*providerCatalog)}
	const provider = "unknown-opencode-modes"
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		provider: map[string]any{"extends": "opencode", "command": []any{filepath.Join(root, "not-launched")}},
	}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{Provider: provider, Cwd: root}
	session := &snapshotCapabilitySession{MockSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: root}), caps: sdk.AgentCapabilities{SupportsDynamicModes: true}}
	defer session.Close()
	observed := srv.agentCapabilities(rec, session)
	if observed.Modes != nil {
		t.Fatal("unavailable mode inventory was recorded as explicit empty")
	}
	rec.CapabilitySnapshot = &observed
	cold := srv.buildAgentSnapshotPayload(rec)
	if cold["capabilities"].(map[string]any)["supportsDynamicModes"] != false || len(cold["availableModes"].([]providers.ModeDefinition)) != 0 {
		t.Fatalf("unknown modes were exposed: %#v", cold)
	}
	srv.providerCatalogs[providerCatalogKey(root)] = &providerCatalog{entries: []map[string]any{{"provider": provider, "status": "ready", "modes": []providers.ModeDefinition{{ID: "review", Label: "Review"}}}}}
	known := srv.buildAgentSnapshotPayload(rec)
	if known["capabilities"].(map[string]any)["supportsDynamicModes"] != true || len(known["availableModes"].([]providers.ModeDefinition)) != 1 {
		t.Fatalf("later scoped observation was ignored: %#v", known)
	}
	// Reading may fill the view, but does not rewrite the durable observation.
	if rec.CapabilitySnapshot.Modes != nil {
		t.Fatal("read rewrote the original observation")
	}
}

func TestColdCapabilitySnapshotUsesOnlyItsScopedModeInventory(t *testing.T) {
	root := t.TempDir()
	a, b, empty, unknown := filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "empty"), filepath.Join(root, "unknown")
	srv := &Server{store: store.New(root), homeDir: root, providerCatalogCacheLoaded: true, providerCatalogs: make(map[string]*providerCatalog)}
	const provider = "scoped-capability"
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		provider: map[string]any{"extends": "acp", "command": []any{filepath.Join(root, "not-launched")}},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct{ cwd, mode string }{{a, "review-a"}, {b, "review-b"}, {empty, ""}} {
		modes := []providers.ModeDefinition{}
		if entry.mode != "" {
			modes = append(modes, providers.ModeDefinition{ID: entry.mode, Label: entry.mode})
		}
		srv.providerCatalogs[providerCatalogKey(entry.cwd)] = &providerCatalog{entries: []map[string]any{{"provider": provider, "status": "ready", "modes": modes}}}
	}
	for _, entry := range []struct{ cwd, mode string }{{a, "review-a"}, {b, "review-b"}, {empty, ""}, {unknown, ""}, {"", ""}} {
		snapshot := srv.agentCapabilities(store.AgentRecord{Provider: provider, Cwd: entry.cwd}, nil)
		if entry.mode == "" {
			if len(snapshot.Modes) != 0 || snapshot.Capabilities.SupportsDynamicModes {
				t.Fatalf("invented modes for %q: %#v", entry.cwd, snapshot)
			}
		} else if len(snapshot.Modes) != 1 || snapshot.Modes[0].ID != entry.mode || !snapshot.Capabilities.SupportsDynamicModes {
			t.Fatalf("wrong scoped modes for %q: %#v", entry.cwd, snapshot)
		}
	}
	// A session's explicit empty observation wins over a later catalog from another session.
	rec := store.AgentRecord{Provider: provider, Cwd: a}
	observed := srv.agentCapabilities(rec, nil)
	observed.Modes = []providers.ModeDefinition{}
	observed.Capabilities.SupportsDynamicModes = false
	rec.CapabilitySnapshot = &observed
	if snapshot := srv.agentCapabilities(rec, nil); len(snapshot.Modes) != 0 || snapshot.Capabilities.SupportsDynamicModes {
		t.Fatalf("cached modes overrode explicit disabled observation: %#v", snapshot)
	}
}

func TestObservedEmptyCapabilitiesAndModesAreNotUnknown(t *testing.T) {
	srv := &Server{store: store.New(t.TempDir())}
	rec := store.AgentRecord{ID: "empty-observation", Provider: "claude", Cwd: t.TempDir()}
	unknown := srv.agentCapabilities(rec, nil)
	if !unknown.Capabilities.CanSelectModel || len(unknown.Modes) == 0 {
		t.Fatal("native adapter defaults were not available before observation")
	}
	rec.CapabilitySnapshot = &sdk.CapabilitySnapshot{AdapterKey: unknown.AdapterKey, Modes: []sdk.ModeDefinition{}}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	observed := srv.agentCapabilities(*stored, nil)
	if observed.Capabilities != (sdk.AgentCapabilities{}) || len(observed.Modes) != 0 {
		t.Fatalf("explicit empty observation was replaced by adapter defaults: %#v", observed)
	}
}

func TestExplicitACPIdentityDoesNotUseNativePiCommand(t *testing.T) {
	srv := &Server{piCommand: "unrelated-native-pi-one"}
	rec := store.AgentRecord{Provider: "pi", Cwd: t.TempDir()}
	config := map[string]any{"extends": "acp", "command": []any{"controlled-acp-peer"}}
	env := []string{"PATH="}
	first, err := srv.capabilityAdapterKey(rec, config, env)
	if err != nil {
		t.Fatal(err)
	}
	srv.piCommand = "unrelated-native-pi-two"
	second, err := srv.capabilityAdapterKey(rec, config, env)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("explicit ACP identity inherited the native Pi override")
	}
}

func TestMalformedPersistedCommandHasNoCapabilityPromises(t *testing.T) {
	srv := &Server{store: store.New(t.TempDir())}
	invalid := map[string]any{"command": []any{"not-launched", ""}}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"claude": invalid}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{Provider: "claude", CapabilitySnapshot: &sdk.CapabilitySnapshot{
		Protocol:           sdk.ProtocolACP,
		Capabilities:       sdk.AgentCapabilities{CanSelectModel: true},
		RewindConversation: true, Modes: []sdk.ModeDefinition{{ID: "stale", Label: "Stale"}},
	}}
	got := srv.agentCapabilities(rec, nil)
	if got.Capabilities != (sdk.AgentCapabilities{}) || got.RewindConversation || got.RewindFiles || got.RewindBoth || len(got.Modes) != 0 {
		t.Fatalf("malformed persisted command retained a capability promise: %#v", got)
	}
	if got.Protocol != sdk.ProtocolACP {
		t.Errorf("lost observed protocol: %q", got.Protocol)
	}
	if !rec.CapabilitySnapshot.Capabilities.CanSelectModel || len(rec.CapabilitySnapshot.Modes) != 1 {
		t.Fatal("read mutated the stored observation")
	}
	if !reflect.DeepEqual(srv.providerConfigFor("claude"), invalid) {
		t.Fatal("read silently discarded invalid configuration")
	}
}

func TestCapabilitySnapshotBindsEnvironmentBeforeProviderStartup(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "launch-settings"))
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"fixture": map[string]any{"extends": "acp", "command": []any{"not-launched"}},
	}}); err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		// The launch environment is already fixed. Later ambient edits belong to the next process.
		t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "next-settings"))
		return &snapshotCapabilitySession{MockSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), caps: sdk.AgentCapabilities{CanSelectModel: true}}, nil
	}
	rec := store.AgentRecord{ID: "startup-environment", Provider: "fixture", Cwd: t.TempDir(), LastStatus: "idle"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.syncPiPersistenceChecked(mp); err != nil {
		t.Fatal(err)
	}
	persisted, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	delete(srv.agents, rec.ID)
	srv.mu.Unlock()
	defer mp.session.Close()
	if caps := srv.agentCapabilities(*persisted, nil); caps.Capabilities.CanSelectModel {
		t.Fatal("startup observation was rebound to the next process's environment")
	}
}

func TestCapabilitySnapshotTracksEffectiveLaunchEnvironment(t *testing.T) {
	root := t.TempDir()
	ambient, selected := filepath.Join(root, "ambient"), filepath.Join(root, "selected")
	for _, dir := range []string{ambient, selected} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "capability-fixture.exe"), []byte("metadata-only fixture"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", ambient)
	t.Setenv("PATHEXT", ".EXE")
	srv := &Server{store: store.New(filepath.Join(root, "home"))}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"fixture": map[string]any{"extends": "acp", "command": []any{"capability-fixture.exe"}, "enabled": false},
	}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{Provider: "fixture", Cwd: root, Config: &store.AgentConfig{Env: map[string]string{"PATH": selected}}}
	observed := srv.agentCapabilities(rec, nil)
	observed.Capabilities.CanSelectModel = true
	rec.CapabilitySnapshot = &observed
	// A shadowed executable cannot invalidate the actual selected launch.
	if err := os.WriteFile(filepath.Join(ambient, "capability-fixture.exe"), []byte("unselected replacement"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !srv.agentCapabilities(rec, nil).Capabilities.CanSelectModel {
		t.Fatal("shadowed ambient executable invalidated the selected runtime")
	}
	if err := os.WriteFile(filepath.Join(selected, "capability-fixture.exe"), []byte("selected replacement with another protocol"), 0o700); err != nil {
		t.Fatal(err)
	}
	if srv.agentCapabilities(rec, nil).Capabilities.CanSelectModel {
		t.Fatal("selected executable replacement reused stale capabilities")
	}
}

func TestCapabilitySnapshotInvalidatesChangedOrUnsetSettingsRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(root, "first-settings"))
	srv := &Server{store: store.New(filepath.Join(root, "home"))}
	rec := store.AgentRecord{Provider: "fixture", Cwd: root}
	remember := func() {
		rec.CapabilitySnapshot = nil
		observed := srv.agentCapabilities(rec, nil)
		observed.Capabilities.CanSelectModel = true
		rec.CapabilitySnapshot = &observed
	}
	remember()
	t.Setenv("CODEX_HOME", filepath.Join(root, "second-settings"))
	if srv.agentCapabilities(rec, nil).Capabilities.CanSelectModel {
		t.Fatal("changed settings root reused stale capabilities")
	}
	remember()
	if err := os.Unsetenv("CODEX_HOME"); err != nil {
		t.Fatal(err)
	}
	if srv.agentCapabilities(rec, nil).Capabilities.CanSelectModel {
		t.Fatal("removed settings root reused stale capabilities")
	}
}

func TestColdCapabilitySnapshotUsesConfiguredAdapter(t *testing.T) {
	srv := &Server{store: store.New(t.TempDir())}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"fixture-claude": map[string]any{"extends": "claude", "enabled": false},
		"claude":         map[string]any{"extends": "acp", "enabled": false},
	}}); err != nil {
		t.Fatal(err)
	}
	caps := srv.buildAgentSnapshotPayload(store.AgentRecord{Provider: "fixture-claude"})["capabilities"].(map[string]any)
	if caps["supportsRewindConversation"] != true || caps["supportsNativeSubagents"] != true {
		t.Fatalf("native alias lost capabilities: %#v", caps)
	}
	caps = srv.buildAgentSnapshotPayload(store.AgentRecord{Provider: "claude"})["capabilities"].(map[string]any)
	if caps["supportsRewindConversation"] != false || caps["supportsRewindBoth"] != false || caps["canSelectModel"] != false {
		t.Fatalf("ACP inherited native capabilities: %#v", caps)
	}
}

func TestCatalogExplicitUnattendedDenialSurvivesDecoration(t *testing.T) {
	root := t.TempDir()
	srv := &Server{store: store.New(root), homeDir: root, providerCatalogCacheLoaded: true, providerCatalogs: make(map[string]*providerCatalog)}
	const provider = "antigravity"
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		provider: map[string]any{"extends": "antigravity", "command": []any{"not-launched"}, "enabled": false},
	}}); err != nil {
		t.Fatal(err)
	}
	srv.providerCatalogs[providerCatalogKey(root)] = &providerCatalog{entries: []map[string]any{{
		"provider": provider, "status": "ready",
		"modes": []providers.ModeDefinition{{ID: "full-access", Label: "Native", IsUnattended: false, UnattendedExplicit: true}},
	}}}
	modes, err := srv.providerModes(provider, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(modes) != 1 || modes[0].ID != "full-access" || modes[0].IsUnattended {
		t.Fatalf("catalog metadata overrode explicit unattended denial: %#v", modes)
	}
}

func TestColdMockCapabilitySnapshotAdvertisesConversationRewind(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := &Server{store: store.New(t.TempDir())}
	snapshot := srv.agentCapabilities(store.AgentRecord{Provider: "mock", Cwd: t.TempDir()}, nil)
	if !snapshot.RewindConversation || snapshot.RewindFiles || snapshot.RewindBoth {
		t.Fatalf("mock rewind capabilities = %+v, want conversation only", snapshot)
	}
}
