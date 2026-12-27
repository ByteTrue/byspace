package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// The agent finds the daemon through these variables; the CLI's defaults name the packaged
// daemon, so a repo home on 6778 would otherwise be a different daemon than the one that
// launched the agent.
func TestAgentEnvNamesThisDaemonAndCaller(t *testing.T) {
	homeDir := filepath.Join(t.TempDir(), "home")
	s := &Server{homeDir: homeDir, listenAddr: "0.0.0.0:6778"}
	env := testAgentEnv(t, s, store.AgentRecord{ID: "agt_1"})

	if got := envValue(env, "BYSPACE_HOME"); got != homeDir {
		t.Errorf("BYSPACE_HOME = %q", got)
	}
	if got := envValue(env, "BYSPACE_AGENT_ID"); got != "agt_1" {
		t.Errorf("BYSPACE_AGENT_ID = %q", got)
	}
	if got := envValue(env, "BYSPACE_HOST"); got != "127.0.0.1:6778" {
		t.Errorf("BYSPACE_HOST = %q, want the loopback form of the wildcard listen", got)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if dir := filepath.Dir(exe); !strings.Contains(envValue(env, "PATH"), dir) {
		t.Errorf("PATH %q does not lead with %q", envValue(env, "PATH"), dir)
	}
	if got := envValue(env, "BYSPACE_AGENT_CREDENTIAL"); got == "" {
		t.Error("agent env is missing its private credential")
	}
}

func TestAgentEnvWithCredentialPreservesChiefCLIIdentity(t *testing.T) {
	s := &Server{homeDir: t.TempDir(), listenAddr: "127.0.0.1:6778"}
	rec := store.AgentRecord{ID: "agt_chief", Config: &store.AgentConfig{Env: map[string]string{
		"BYSPACE_AGENT_ID":         "agt_spoofed",
		"BYSPACE_AGENT_CREDENTIAL": "attacker-controlled",
	}}}
	env := s.agentEnvForConfig(rec, "generated-agent-credential", os.Environ(), nil)
	if got := envValue(env, "BYSPACE_AGENT_ID"); got != "agt_chief" {
		t.Fatalf("BYSPACE_AGENT_ID = %q, want agt_chief", got)
	}
	if got := envValue(env, "BYSPACE_AGENT_CREDENTIAL"); got != "generated-agent-credential" {
		t.Fatalf("BYSPACE_AGENT_CREDENTIAL = %q, want generated-agent-credential", got)
	}
}

func TestAgentEnvOverridesExistingValues(t *testing.T) {
	env := setEnv([]string{"BYSPACE_HOME=/old", "PATH=/bin"}, "BYSPACE_HOME", "/new")
	var homes []string
	for _, entry := range env {
		if strings.HasPrefix(entry, "BYSPACE_HOME=") {
			homes = append(homes, entry)
		}
	}
	if len(homes) != 1 || homes[0] != "BYSPACE_HOME=/new" {
		t.Fatalf("BYSPACE_HOME entries = %v, want exactly the override", homes)
	}
	if got := envValue(env, "PATH"); got != "/bin" {
		t.Errorf("PATH = %q, want the untouched entry", got)
	}
}

func TestDialableAddr(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:6777":   "127.0.0.1:6777",
		"0.0.0.0:6778":     "127.0.0.1:6778",
		"[::]:6779":        "127.0.0.1:6779",
		":6780":            "127.0.0.1:6780",
		"":                 "",
		"unix:/tmp/x.sock": "",
		"/tmp/x.sock":      "",
	}
	for listen, want := range cases {
		if got := dialableAddr(listen); got != want {
			t.Errorf("dialableAddr(%q) = %q, want %q", listen, got, want)
		}
	}
}

func TestPrependPathDirLeavesAnExistingEntryAlone(t *testing.T) {
	sep := string(os.PathListSeparator)
	path := "/a" + sep + "/b"
	if got := prependPathDir("/a", path); got != path {
		t.Errorf("prependPathDir = %q, want %q", got, path)
	}
	if got := prependPathDir("/c", path); got != "/c"+sep+path {
		t.Errorf("prependPathDir = %q", got)
	}
}

// A per-agent environment reaches the provider process, and it cannot rewrite the identity BySpace
// puts there: an agent that could change BYSPACE_AGENT_ID could act as another agent.
func TestAgentEnvAppliesUserVariablesWithoutLosingIdentity(t *testing.T) {
	s := &Server{homeDir: t.TempDir(), listenAddr: "127.0.0.1:6778"}
	rec := store.AgentRecord{ID: "agt_1"}
	rec.Config = &store.AgentConfig{Env: map[string]string{
		"ANTHROPIC_BASE_URL": "https://proxy.example",
		"BYSPACE_AGENT_ID":   "agt_someone_else",
	}}
	env := testAgentEnv(t, s, rec)

	if got := envValue(env, "ANTHROPIC_BASE_URL"); got != "https://proxy.example" {
		t.Errorf("ANTHROPIC_BASE_URL = %q, want the per-agent value", got)
	}
	if got := envValue(env, "BYSPACE_AGENT_ID"); got != "agt_1" {
		t.Errorf("BYSPACE_AGENT_ID = %q, want the real id to win", got)
	}
}

// The provider entry's env is the baseline an ACP agent needs to reach its backend; the per-agent
// env rides on top of it, and the BySpace identity wins over both. Without the provider layer an
// `extends: "acp"` provider's API key never reached the process and every request failed auth.
func TestAgentEnvAppliesProviderEnvBeneathPerAgentEnv(t *testing.T) {
	homeDir := filepath.Join(t.TempDir(), "home")
	st := store.New(homeDir)
	st.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{
			"my-agent": map[string]any{
				"extends": "acp",
				"label":   "My Agent",
				"command": []any{"my-agent", "--acp"},
				"env": map[string]any{
					"MY_API_KEY":         "provider-key",
					"ANTHROPIC_BASE_URL": "https://provider.example",
				},
			},
		},
	})
	s := &Server{homeDir: homeDir, listenAddr: "127.0.0.1:6778", store: st}
	rec := store.AgentRecord{ID: "agt_1", Provider: "my-agent"}
	rec.Config = &store.AgentConfig{Env: map[string]string{
		"ANTHROPIC_BASE_URL": "https://per-agent.example",
		"BYSPACE_AGENT_ID":   "agt_someone_else",
	}}
	env := testAgentEnv(t, s, rec)

	if got := envValue(env, "MY_API_KEY"); got != "provider-key" {
		t.Errorf("MY_API_KEY = %q, want the provider-config value", got)
	}
	if got := envValue(env, "ANTHROPIC_BASE_URL"); got != "https://per-agent.example" {
		t.Errorf("ANTHROPIC_BASE_URL = %q, want the per-agent value to win", got)
	}
	if got := envValue(env, "BYSPACE_AGENT_ID"); got != "agt_1" {
		t.Errorf("BYSPACE_AGENT_ID = %q, want the real id to win", got)
	}
}

// Windows inherits variable names with the parent's spelling — Explorer hands the daemon `Path`.
// Treating that as a different name left the real PATH untouched and added a second one holding
// only our directory; the child resolved the later entry and lost node.
func TestEnvHelpersMatchNamesRegardlessOfCase(t *testing.T) {
	env := []string{"Path=/usr/bin", "HOME=/home/user"}
	if got := envValue(env, "PATH"); got != "/usr/bin" {
		t.Fatalf("envValue = %q, want the inherited value", got)
	}
	out := setEnv(env, "PATH", "/opt/byspace:/usr/bin")
	paths := 0
	for _, entry := range out {
		if name, _, ok := strings.Cut(entry, "="); ok && strings.EqualFold(name, "PATH") {
			paths++
		}
	}
	if paths != 1 {
		t.Fatalf("PATH-style entries = %d in %v, want exactly the replaced one", paths, out)
	}
	if got := envValue(out, "PATH"); got != "/opt/byspace:/usr/bin" {
		t.Errorf("PATH = %q, want the replacement", got)
	}
}

func testAgentEnv(t *testing.T, srv *Server, rec store.AgentRecord) []string {
	t.Helper()
	var config map[string]any
	if srv.store != nil {
		config = srv.providerConfigFor(rec.Provider)
	}
	env, err := srv.agentEnvForLaunch(rec, config)
	if err != nil {
		t.Fatal(err)
	}
	return env
}
