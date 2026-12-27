package server

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestAgentEnvironmentUsesEffectiveProviderConfig(t *testing.T) {
	homeDir := t.TempDir()
	st := store.New(homeDir)
	rawDerived := map[string]any{"extends": "claude", "label": "Derived", "env": map[string]any{"ORDER": "derived"}}
	st.SaveDaemonConfig(map[string]any{"providers": map[string]any{
		"claude": map[string]any{
			"command":         []any{"fixture-only", "base-arg"},
			"env":             map[string]any{"BASE": "base", "ORDER": "base"},
			"disallowedTools": []any{"WebSearch"}, "enabled": false,
		},
		"derived": rawDerived,
	}})
	srv := &Server{homeDir: homeDir, store: st, listenAddr: "127.0.0.1:12345"}
	resolved := srv.providerConfigFor("derived")
	if !reflect.DeepEqual(resolved["command"], []any{"fixture-only", "base-arg"}) || !reflect.DeepEqual(resolved["disallowedTools"], []any{"WebSearch"}) {
		t.Fatalf("effective launch config = %#v", resolved)
	}
	if _, inherited := resolved["enabled"]; inherited {
		t.Fatal("derived provider inherited the base's disabled state")
	}
	env := srv.agentEnvForConfig(store.AgentRecord{ID: "derived-agent", Provider: "derived", Config: &store.AgentConfig{Env: map[string]string{"ORDER": "session"}}}, "fixture-credential", []string{"PATH=/fixture/bin"}, resolved)
	if !slices.Contains(env, "BASE=base") || !slices.Contains(env, "ORDER=session") {
		t.Fatalf("inherited environment = %v", env)
	}
	saved := st.LoadDaemonConfig()["providers"].(map[string]any)["derived"]
	if !reflect.DeepEqual(saved, rawDerived) {
		t.Fatalf("effective fields were persisted into the raw provider: %#v", saved)
	}
}

func TestAgentEnvironmentLayersKeepDaemonIdentity(t *testing.T) {
	homeDir := filepath.Join(t.TempDir(), "daemon")
	st := store.New(homeDir)
	st.SaveDaemonConfig(map[string]any{"providers": map[string]any{"fixture": map[string]any{
		"extends": "acp", "label": "Fixture", "command": []any{"fixture-only"},
		"unsetEnv": []any{"REMOVE", "RESTORE", "BYSPACE_HOME", "BYSPACE_AGENT_ID", "BYSPACE_AGENT_CREDENTIAL"},
		"env": map[string]any{
			"RESTORE": "provider", "ORDER": "provider", "NO_PROXY": "provider.invalid",
			"BYSPACE_HOME": "provider-home", "BYSPACE_AGENT_ID": "provider-agent", "BYSPACE_AGENT_CREDENTIAL": "provider-fixture",
		},
	}}})
	srv := &Server{homeDir: homeDir, store: st, listenAddr: "127.0.0.1:12345"}
	rec := store.AgentRecord{ID: "fixture-agent", Provider: "fixture", Config: &store.AgentConfig{Env: map[string]string{
		"ORDER": "session", "CLAUDECODE": "session-parent", "BYSPACE_NODE_ENV": "session-runtime",
		"BYSPACE_HOME": "session-home", "BYSPACE_HOST": "session-host", "BYSPACE_AGENT_ID": "session-agent", "BYSPACE_AGENT_CREDENTIAL": "session-fixture",
	}}}
	env := srv.agentEnvForConfig(rec, "daemon-fixture", []string{
		"PATH=/fixture/bin", "REMOVE=ambient", "RESTORE=ambient", "ORDER=ambient",
		"HTTP_PROXY=http://127.0.0.1:12346", "NO_PROXY=ambient.invalid", "PI_SESSION_ID=parent-session",
	}, srv.providerConfigFor("fixture"))
	for _, want := range []string{
		"RESTORE=provider", "ORDER=session", "NO_PROXY=provider.invalid,127.0.0.1,localhost,::1",
		"HTTP_PROXY=http://127.0.0.1:12346", "BYSPACE_HOME=" + homeDir, "BYSPACE_HOST=127.0.0.1:12345",
		"BYSPACE_AGENT_ID=fixture-agent", "BYSPACE_AGENT_CREDENTIAL=daemon-fixture",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %q in %v", want, env)
		}
	}
	for _, key := range []string{"REMOVE", "CLAUDECODE", "BYSPACE_NODE_ENV", "PI_SESSION_ID"} {
		if got := envValue(env, key); got != "" {
			t.Errorf("removed key %s reached provider: %q", key, got)
		}
	}
}
