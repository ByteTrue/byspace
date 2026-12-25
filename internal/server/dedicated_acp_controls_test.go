package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/providercommand"
)

// Validate the complete launch before constructing a server or saving any provider config.
func dedicatedACPServer(t *testing.T, provider, scenario string, env map[string]string) *Server {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("../../web/e2e/fixtures/dedicated-acp-controls.mjs")
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{node, script}
	for i, name := range paths {
		if !filepath.IsAbs(name) {
			t.Fatalf("nonabsolute fixture path: %q", name)
		}
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || i == 0 && runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
			t.Fatalf("invalid fixture file: %s", resolved)
		}
		if i == 0 && runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(resolved), ".exe") {
			t.Fatalf("fixture executable must not use a shell shim: %s", resolved)
		}
		file, err := os.Open(resolved)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		paths[i] = resolved
	}
	tail := "--acp"
	if provider == "cursor" {
		tail = "acp"
	}
	command := []string{paths[0], paths[1], "--byspace-fixture", provider, scenario, "--", tail}
	if _, err := providercommand.Parse(command); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "APPDATA", "LOCALAPPDATA", "GH_CONFIG_DIR"} {
		t.Setenv(key, home)
	}
	t.Setenv("NODE_OPTIONS", "")
	t.Setenv("NODE_PATH", "")
	srv := newAgentCreateTestServer(t)
	configured := map[string]any{}
	for _, id := range []string{"claude", "codex", "opencode", "pi", "mock"} {
		configured[id] = map[string]any{"enabled": false}
	}
	entry := map[string]any{"extends": "acp", "command": command}
	if len(env) > 0 {
		values := make(map[string]any, len(env))
		for key, value := range env {
			values[key] = value
		}
		entry["env"] = values
	}
	configured[provider] = entry
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": configured}); err != nil {
		t.Fatal(err)
	}
	saved, err := providercommand.Parse(srv.providerConfigFor(provider)["command"])
	if err != nil || !reflect.DeepEqual(saved, command) {
		t.Fatalf("controlled command did not round trip exactly: %v, %v", saved, err)
	}
	return srv
}

func TestDedicatedCursorFeatureAcknowledgement(t *testing.T) {
	syncDir := t.TempDir()
	prompted := filepath.Join(syncDir, "prompted")
	release := filepath.Join(syncDir, "release")
	srv := dedicatedACPServer(t, "cursor", "reject", map[string]string{
		"BYSPACE_ACP_FIXTURE_PROMPTED":       prompted,
		"BYSPACE_ACP_FIXTURE_PROMPT_RELEASE": release,
	})
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0600) })
	rec := createTestAgent(t, srv, map[string]any{"config": map[string]any{"provider": "cursor", "cwd": t.TempDir(), "model": "standard"}})
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	original := mp.session
	setFast := func(value string) map[string]any {
		sink := &recordingSink{}
		srv.handleAgentParityOps(t.Context(), sink, "set_agent_feature_request", request(t, map[string]any{"agentId": rec.ID, "featureId": "fast", "value": value}))
		return responsePayload(t, sink)
	}
	if response := setFast("on"); response["accepted"] != true {
		t.Fatalf("enable Fast: %v", response)
	}
	if err := mp.session.Prompt(t.Context(), "Report native settings", nil); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(prompted)
		return err == nil
	}, "controlled ACP prompt to enter its active turn")
	observer := attachTestBroadcastClient(t, srv)
	response := setFast("off")
	if response["accepted"] != false || !strings.Contains(response["error"].(string), "Fast is temporarily unavailable") {
		t.Fatalf("rejected Fast must reach the caller: %v", response)
	}
	saved, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Config.FeatureValues["fast"] != "on" {
		t.Fatalf("rejected Fast persisted: %+v", saved.Config)
	}
	if mp.session != original {
		t.Fatal("rejected Fast replaced native session")
	}
	features := srv.agentFeatureDefinitions(*saved)
	if len(features) != 1 || features[0].ID != "fast" || features[0].DefaultValue != "on" {
		t.Fatalf("rejected Fast changed native features: %+v", features)
	}
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := mp.session.WaitForFinish(ctx); err != nil {
		t.Fatalf("controlled ACP prompt did not finish: %v", err)
	}
	assertNoNativeControlBroadcasts(t, observer)
}

func TestDedicatedProfileInheritsDiscoveredFeatures(t *testing.T) {
	srv := dedicatedACPServer(t, "copilot", "success", nil)
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"office": map[string]any{"extends": "copilot"}, "work": map[string]any{"extends": "office"}}})
	selection := &launchSelection{Provider: new("work"), Model: new("standard"), FeatureValues: map[string]any{"agent": "reviewer"}}
	var cfg createAgentConfig
	if err := srv.prepareAgentLaunch(t.Context(), &cfg, "", selection, t.TempDir(), "", ""); err != nil {
		t.Fatal(err)
	}
	if *cfg.Provider != "work" || cfg.FeatureValues["agent"] != "reviewer" {
		t.Fatalf("lost selection: %+v", cfg)
	}
	selection.FeatureValues["agent"] = "not-advertised"
	if err := srv.prepareAgentLaunch(t.Context(), &createAgentConfig{}, "", selection, t.TempDir(), "", ""); err == nil || !strings.Contains(err.Error(), "unsupported value") {
		t.Fatalf("unadvertised selection: %v", err)
	}
}

func TestDedicatedProfileFeaturesExpandHome(t *testing.T) {
	srv := dedicatedACPServer(t, "copilot", "success", nil)
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "list_provider_features_request", "requestId": "profile-home", "provider": "copilot",
		"draftConfig": map[string]any{"provider": "copilot", "cwd": "~", "model": "standard"},
	}))
	response := responsePayload(t, sink)
	features, ok := response["features"].([]any)
	if !ok {
		t.Fatalf("profile features: %v", response)
	}
	for _, raw := range features {
		feature := raw.(map[string]any)
		if feature["id"] == "agent" {
			if len(feature["options"].([]any)) != 2 {
				t.Fatalf("custom agent and Default missing: %v", feature)
			}
			return
		}
	}
	t.Fatalf("profile at ~ did not discover Copilot custom agents: %v", response)
}
