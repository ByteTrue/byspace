package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func runScopedLaunchHelper() int {
	file, err := os.OpenFile(os.Getenv("BYSPACE_SCOPED_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return 40
	}
	_ = json.NewEncoder(file).Encode(os.Args[1:])
	_ = file.Close()
	if raw := os.Getenv("BYSPACE_SCOPED_EXPECT_ARGV"); raw != "" {
		var expected []string
		if json.Unmarshal([]byte(raw), &expected) != nil || !slices.Equal(os.Args[1:], expected) {
			return 43
		}
	}
	if len(os.Args) < 3 || os.Args[1] != "scoped-prefix" || os.Getenv("SCOPED_VALUE") != "resolved" {
		return 41
	}
	if _, present := os.LookupEnv("SCOPED_REMOVED"); present {
		return 42
	}
	if os.Args[len(os.Args)-1] == "--version" {
		fmt.Println("2.1.122")
		return 0
	}
	switch os.Args[2] {
	case "models":
		fmt.Println("fixture/scoped-model")
	default:
		fmt.Println(`{"type":"system","subtype":"init","models":[{"value":"scoped-model"}]}`)
	}
	return 0
}

func scopedLaunchConfig(t *testing.T) (map[string]any, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "launches.jsonl")
	t.Setenv("BYSPACE_PROVIDER_HELPER", "scoped-launch")
	t.Setenv("BYSPACE_SCOPED_LOG", log)
	t.Setenv("SCOPED_VALUE", "ambient")
	t.Setenv("SCOPED_REMOVED", "ambient")
	return map[string]any{
		"command":  []any{mustTestExecutable(t), "scoped-prefix"},
		"unsetEnv": []any{"SCOPED_REMOVED"},
		"env":      map[string]any{"SCOPED_VALUE": "resolved", "CLAUDE_CONFIG_DIR": t.TempDir()},
	}, log
}

func requireSingleScopedLaunch(t *testing.T, log, operation string) {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly one deliberate launch, got %s", data)
	}
	var args []string
	if err := json.Unmarshal([]byte(lines[0]), &args); err != nil {
		t.Fatal(err)
	}
	if len(args) < 2 || !slices.Equal(args[:2], []string{"scoped-prefix", operation}) {
		t.Fatalf("launch arguments = %v", args)
	}
}

func TestScopedClaudeVersionLaunchesOnce(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	if got := ProbeClaudeCodeVersion(t.Context(), config); got != "2.1.122" {
		t.Fatalf("version = %q", got)
	}
	requireSingleScopedLaunch(t, log, "--version")
}

func TestScopedOpenCodeModelsLaunchesOnce(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	models := probeOpenCodeModels(t.Context(), mustTestExecutable(t), []string{"scoped-prefix"}, t.TempDir(), ProviderEnvironment(os.Environ(), config))
	if len(models) != 1 || models[0].ID != "fixture/scoped-model" {
		t.Fatalf("models = %+v", models)
	}
	requireSingleScopedLaunch(t, log, "models")
}

func TestScopedCatalogPresenceDoesNotLaunch(t *testing.T) {
	for _, base := range []string{"codex", "claude", "pi", "opencode"} {
		t.Run(base, func(t *testing.T) {
			config, log := scopedLaunchConfig(t)
			entries := BuildSnapshotEntriesFor(nil, "", map[string]any{"scoped-fixture": map[string]any{
				"extends": base, "command": config["command"], "env": config["env"], "unsetEnv": config["unsetEnv"],
			}}, []string{"scoped-fixture"})
			if len(entries) != 1 || entries[0]["status"] != "ready" {
				t.Fatalf("entries = %+v", entries)
			}
			if data, err := os.ReadFile(log); !os.IsNotExist(err) {
				t.Fatalf("presence executed a provider: %s (%v)", data, err)
			}
		})
	}
}

func TestScopedClaudeModelsUsesConfiguredPath(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	exe := mustTestExecutable(t)
	config["command"] = []any{filepath.Base(exe), "scoped-prefix"}
	config["env"].(map[string]any)["PATH"] = filepath.Dir(exe)
	models, err := ProbeClaudeModels(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := models["scoped-model"]; !ok {
		t.Fatalf("models = %v", models)
	}
	requireSingleScopedLaunch(t, log, "-p")
}

func TestScopedOpenCodeSessionUsesResolvedEndpointAndAuth(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, password, ok := r.BasicAuth()
		if !ok || password != "scoped-fixture" {
			http.Error(w, "wrong fixture auth", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/session" && r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"scoped-session"}}`))
			return
		}
		if r.URL.Path == "/api/session/scoped-session" && r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"id":"scoped-session","agent":"build"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer peer.Close()
	t.Setenv("OPENCODE_COMMAND", "")
	t.Setenv("OPENCODE_SERVER_URL", peer.URL+"/ambient")
	t.Setenv("OPENCODE_SERVER_PASSWORD", "ambient-fixture")
	session, err := StartProviderSession(LaunchConfig{
		Provider: "opencode", Cwd: t.TempDir(),
		ProviderConfig: map[string]any{"command": []any{filepath.Join(t.TempDir(), "must-not-launch")}},
		Env:            []string{"OPENCODE_SERVER_URL=" + peer.URL, "OPENCODE_SERVER_PASSWORD=scoped-fixture"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	state, err := session.GetState(t.Context())
	if err != nil || state.SessionID != "scoped-session" {
		t.Fatalf("session = %+v, %v", state, err)
	}
}

func TestScopedLaunchResolvesOnlyConfiguredPath(t *testing.T) {
	dir := t.TempDir()
	name := "scoped-launch"
	if runtime.GOOS == "windows" {
		name += ".cmd"
	}
	command := filepath.Join(dir, name)
	if err := os.WriteFile(command, []byte("synthetic executable presence only"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	_, got, _, err := ResolveProviderLaunch(LaunchConfig{
		Provider: "scoped-fixture", ProviderConfig: map[string]any{"command": []any{name}},
		Env: []string{"PATH=" + dir},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != command {
		t.Fatalf("resolved %q, want configured PATH %q", got, command)
	}
}

func TestScopedEmptyEnvironmentProcess(t *testing.T) {
	if !slices.Contains(os.Args, "scoped-empty-environment") {
		return
	}
	if _, ok := os.LookupEnv("SCOPED_VALUE"); ok {
		t.Fatal("empty environment inherited a configured or ambient value")
	}
}

func TestScopedAvailabilityExplicitEmptyEnvironment(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	config["command"] = []any{mustTestExecutable(t), "-test.run=^TestScopedEmptyEnvironmentProcess$", "--", "scoped-empty-environment"}
	if err := CheckLaunchAvailability(t.Context(), LaunchConfig{Provider: "claude", ProviderConfig: config, Env: []string{}}); err != nil {
		t.Fatalf("explicit empty environment: %v", err)
	}
	if data, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Fatalf("empty environment inherited ambient log: %s (%v)", data, err)
	}
}

func TestScopedDiagnosticLaunchesOnce(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	config["extends"] = "claude"
	diagnostic := BuildProviderDiagnostic(t.Context(), "scoped-fixture", "", config)
	if !strings.Contains(diagnostic, "Version: 2.1.122") {
		t.Fatalf("diagnostic = %s", diagnostic)
	}
	requireSingleScopedLaunch(t, log, "--version")
}

func TestScopedOpenCodeExternalCatalogFailureDoesNotLaunch(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fixture unavailable", http.StatusServiceUnavailable)
	}))
	defer peer.Close()
	env := ProviderEnvironment(os.Environ(), config, map[string]string{"OPENCODE_SERVER_URL": peer.URL})
	catalog := ProbeOpenCodeCatalog(t.Context(), t.TempDir(), mustTestExecutable(t), []string{"scoped-prefix"}, t.TempDir(), env)
	if catalog.Error == "" || len(catalog.Models) != 0 {
		t.Fatalf("external failure = %+v", catalog)
	}
	if data, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Fatalf("external server failure launched local CLI: %s (%v)", data, err)
	}
}

func TestScopedMalformedInheritedCommandNeverFallsBack(t *testing.T) {
	base, log := scopedLaunchConfig(t)
	exe := mustTestExecutable(t)
	base["command"] = []any{exe, "scoped-prefix", 7}
	base["enabled"] = false
	configs := EffectiveProviderConfigs(map[string]any{
		"claude":           base,
		"scoped-inherited": map[string]any{"extends": "claude"},
		"scoped-repaired":  map[string]any{"extends": "claude", "command": []any{exe, "scoped-prefix"}},
	})
	for _, id := range []string{"claude", "scoped-inherited"} {
		cfg := LaunchConfig{Provider: id, ProviderConfig: configs[id].(map[string]any), CommandOverride: exe}
		if _, _, _, err := ResolveProviderLaunch(cfg); err == nil {
			t.Fatalf("%s accepted a malformed inherited command", id)
		}
		if err := CheckLaunchAvailability(t.Context(), cfg); err == nil {
			t.Fatalf("%s probed an override instead of rejecting malformed argv", id)
		}
	}
	if data, err := os.ReadFile(log); !os.IsNotExist(err) {
		t.Fatalf("malformed command launched: %s (%v)", data, err)
	}
	repaired := configs["scoped-repaired"].(map[string]any)
	if repaired["enabled"] == false {
		t.Fatal("derived override inherited disabled state")
	}
	if err := CheckLaunchAvailability(t.Context(), LaunchConfig{Provider: "scoped-repaired", ProviderConfig: repaired}); err != nil {
		t.Fatalf("valid derived command did not replace malformed base: %v", err)
	}
	requireSingleScopedLaunch(t, log, "--version")
}

func TestScopedAvailabilityUsesPrefixAndEnvironment(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	err := CheckLaunchAvailability(t.Context(), LaunchConfig{Provider: "claude", ProviderConfig: config, Env: ProviderEnvironment(os.Environ(), config)})
	if err != nil {
		t.Fatal(err)
	}
	requireSingleScopedLaunch(t, log, "--version")
}

func TestScopedOverrideRetainsWrapperArguments(t *testing.T) {
	config, log := scopedLaunchConfig(t)
	config["extends"] = "acp"
	config["command"] = []any{"old-wrapper", "scoped-prefix", " spaced "}
	config["env"].(map[string]any)["WORK_COMMAND"] = mustTestExecutable(t)
	t.Setenv("WORK_COMMAND", "ambient-wrapper")
	t.Setenv("BYSPACE_SCOPED_EXPECT_ARGV", `["scoped-prefix"," spaced ","--version"]`)
	launch := LaunchConfig{Provider: "work", ProviderConfig: config}
	spec, cmd, argv, err := ProviderCommandForLaunch(launch)
	if err != nil || spec.Protocol != "acp" || cmd != mustTestExecutable(t) || !slices.Equal(argv, []string{"old-wrapper", "scoped-prefix", " spaced "}) {
		t.Fatal("override lost the configured argv")
	}
	if err := CheckLaunchAvailability(t.Context(), launch); err != nil {
		t.Fatal(err)
	}
	requireSingleScopedLaunch(t, log, " spaced ")
}
