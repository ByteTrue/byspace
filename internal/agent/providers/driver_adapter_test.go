package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func openCodeCatalogServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session":
			_, _ = w.Write([]byte(`{"data":[{"id":"ses_1","title":"Alias history","time":{"updated":"2026-01-02T00:00:00Z"}}],"cursor":{"next":null}}`))
		case "/api/model":
			_, _ = w.Write([]byte(`{"data":[{"providerID":"fixture","id":"one","name":"Native One","enabled":true}]}`))
		case "/api/provider":
			_, _ = w.Write([]byte(`{"data":[{"id":"fixture"}]}`))
		case "/api/agent":
			_, _ = w.Write([]byte(`{"data":[{"id":"review","name":"Review","mode":"primary"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestProbeProviderCatalogUsesResolvedProtocol(t *testing.T) {
	server := openCodeCatalogServer(t)
	for _, tc := range []struct {
		name, provider string
		config         map[string]any
	}{
		{"built-in", "opencode", map[string]any{"command": []any{server.URL}}},
		{"derived alias", "work-opencode", map[string]any{"extends": "opencode", "command": []any{server.URL}}},
		{"protocol override", "pi", map[string]any{"extends": "opencode", "command": []any{server.URL}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog, err := ProbeProviderCatalog(t.Context(), LaunchConfig{
				Provider: tc.provider, ProviderConfig: tc.config, Cwd: t.TempDir(),
				Env: []string{"OPENCODE_SERVER_URL=", "OPENCODE_SERVER_PASSWORD="},
			})
			if err != nil {
				t.Fatal(err)
			}
			if catalog.Error != "" {
				t.Fatalf("catalog error = %q", catalog.Error)
			}
			if len(catalog.Models) != 1 || catalog.Models[0].ID != "fixture/one" || catalog.Models[0].Provider != tc.provider {
				t.Fatalf("models = %+v", catalog.Models)
			}
			if len(catalog.Modes) != 1 || catalog.Modes[0].ID != "review" {
				t.Fatalf("modes = %+v", catalog.Modes)
			}
		})
	}

	if _, err := ProbeProviderCatalog(t.Context(), LaunchConfig{
		Provider: "team", ProviderConfig: map[string]any{"extends": "acp", "command": []any{"synthetic-412-missing"}}, Cwd: t.TempDir(),
	}); err == nil {
		t.Fatal("missing ACP launcher was reported as a successful probe")
	}
	if _, err := ProbeProviderCatalog(t.Context(), LaunchConfig{
		Provider: "work", ProviderConfig: map[string]any{"extends": "opencode", "command": []any{"synthetic-412", "private-argument", ""}}, Cwd: t.TempDir(),
	}); err == nil || !strings.Contains(err.Error(), "command[2]") || strings.Contains(err.Error(), "private-argument") {
		t.Fatalf("malformed launcher error = %v", err)
	}
}

func TestProbeProviderCatalogCodexOverrideAndFailure(t *testing.T) {
	exe := mustTestExecutable(t)
	env := func(failMethod string) []string {
		return append(os.Environ(), "BYSPACE_PROVIDER_HELPER=jsonrpc-error", "BYSPACE_PROVIDER_HELPER_FAIL_METHOD="+failMethod)
	}
	catalog, err := ProbeProviderCatalog(t.Context(), LaunchConfig{
		Provider: "pi", ProviderConfig: map[string]any{"extends": "codex", "command": []any{exe}}, Cwd: t.TempDir(), Env: env(""),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 1 || catalog.Models[0].ID != "fixture-model" || catalog.Models[0].Provider != "pi" || !catalog.ModelsProvided {
		t.Fatalf("catalog = %+v", catalog)
	}
	if _, err := ProbeProviderCatalog(t.Context(), LaunchConfig{
		Provider: "pi", ProviderConfig: map[string]any{"extends": "codex", "command": []any{exe}}, Cwd: t.TempDir(), Env: env("model/list"),
	}); err == nil || !strings.Contains(err.Error(), "native startup rejected") {
		t.Fatalf("probe failure = %v", err)
	}
}

func TestListProviderSessionsNativeAliases(t *testing.T) {
	tmp := t.TempDir()
	workDir := tmp
	claudeRoot := tmp + string(os.PathSeparator) + "claude"
	projectDir := ClaudeProjectDir(workDir, claudeRoot)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	encodedCwd, err := json.Marshal(workDir)
	if err != nil {
		t.Fatal(err)
	}
	transcript := `{"type":"user","isSidechain":false,"sessionId":"11111111-1111-4111-8111-111111111111","cwd":` + string(encodedCwd) + `,"timestamp":"2026-12-17T01:00:00Z","message":{"role":"user","content":"History title"}}` + "\n"
	if err := os.WriteFile(projectDir+string(os.PathSeparator)+"11111111-1111-4111-8111-111111111111.jsonl", []byte(transcript), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		provider, label string
		config          map[string]any
	}{
		{"claude", "Claude", map[string]any{"env": map[string]any{"CLAUDE_CONFIG_DIR": claudeRoot}}},
		{"work-claude", "Work Claude", map[string]any{"extends": "claude", "label": "Work Claude", "env": map[string]any{"CLAUDE_CONFIG_DIR": claudeRoot}}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			sessions, err := ListProviderSessions(t.Context(), LaunchConfig{Provider: tc.provider, ProviderConfig: tc.config, Cwd: workDir}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(sessions) != 1 || sessions[0].ProviderHandleID != "11111111-1111-4111-8111-111111111111" || sessions[0].Provider != tc.provider || sessions[0].ProviderLabel != tc.label {
				t.Fatalf("sessions = %+v", sessions)
			}
		})
	}

	piDir := tmp + string(os.PathSeparator) + "pi-sessions"
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	piSession := `{"type":"session","id":"sess_412","cwd":` + string(encodedCwd) + `,"timestamp":"2026-04-20T01:00:00.000Z"}` + "\n" +
		`{"type":"session_info","name":"Pi history"}` + "\n" +
		`{"type":"message","timestamp":"2026-04-20T01:01:00.000Z","message":{"role":"user","content":"Pi prompt"}}` + "\n"
	if err := os.WriteFile(piDir+string(os.PathSeparator)+"session.jsonl", []byte(piSession), 0o600); err != nil {
		t.Fatal(err)
	}
	piConfig := map[string]any{"extends": "pi", "label": "Work Pi", "options": map[string]any{"sessionDir": piDir}}
	sessions, err := ListProviderSessions(t.Context(), LaunchConfig{Provider: "work-pi", ProviderConfig: piConfig, Cwd: workDir}, 10)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != "sess_412" || sessions[0].Title != "Pi history" || sessions[0].Provider != "work-pi" || sessions[0].ProviderLabel != "Work Pi" {
		t.Fatalf("pi alias sessions = %+v, %v", sessions, err)
	}
	hostOverride := map[string]any{"env": map[string]any{"HOME": tmp, "USERPROFILE": tmp}}
	sessions, err = ListProviderSessions(t.Context(), LaunchConfig{Provider: "pi", ProviderConfig: hostOverride, Cwd: workDir, PiSessionDir: piDir}, 10)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != "sess_412" || sessions[0].Provider != "pi" || sessions[0].ProviderLabel != "Pi" {
		t.Fatalf("pi host override sessions = %+v, %v", sessions, err)
	}
	if _, err := ListProviderSessions(t.Context(), LaunchConfig{
		Provider: "work-pi", ProviderConfig: map[string]any{"extends": "pi", "options": map[string]any{"rpcTimeoutMs": 0}}, Cwd: workDir,
	}, 10); err == nil {
		t.Fatal("invalid Pi option was accepted by session listing")
	}
	if _, err := ListProviderSessions(t.Context(), LaunchConfig{
		Provider: "pi", ProviderConfig: map[string]any{}, Cwd: workDir, Env: []string{},
	}, 10); err == nil || !strings.Contains(err.Error(), "history directory") {
		t.Fatalf("Pi without history location error = %v", err)
	}

	ompRoot := tmp + string(os.PathSeparator) + "omp-home"
	ompSessionDir := ompRoot + string(os.PathSeparator) + "agent" + string(os.PathSeparator) + "sessions" + string(os.PathSeparator) + "project"
	if err := os.MkdirAll(ompSessionDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ompSession := `{"type":"session","id":"omp-412","cwd":` + string(encodedCwd) + `}` + "\n" +
		`{"type":"message","timestamp":"2025-01-01T00:00:00Z","message":{"role":"user","content":"OMP prompt"}}` + "\n"
	if err := os.WriteFile(ompSessionDir+string(os.PathSeparator)+"session.jsonl", []byte(ompSession), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err = ListProviderSessions(t.Context(), LaunchConfig{
		Provider: "work-omp", ProviderConfig: map[string]any{"extends": "omp", "label": "Work OMP"}, Cwd: workDir,
		Env: []string{"OMP_HOME=" + ompRoot},
	}, 10)
	if err != nil || len(sessions) != 1 || sessions[0].SessionID != "omp-412" || sessions[0].Provider != "work-omp" || sessions[0].ProviderLabel != "Work OMP" {
		t.Fatalf("omp alias sessions = %+v, %v", sessions, err)
	}
}

func TestDriverAdaptersCoverSupportedProtocols(t *testing.T) {
	for _, protocol := range []sdk.Protocol{
		sdk.ProtocolClaudeStream, sdk.ProtocolCodexRPC, sdk.ProtocolOpenCodeHTTP,
		sdk.ProtocolPiRPC, sdk.ProtocolOMPRPC, sdk.ProtocolMSP, sdk.ProtocolACP, sdk.ProtocolMockNative,
	} {
		adapter, ok := DriverForProtocol(protocol)
		if !ok || adapter.Protocol() != protocol || adapter.launch == nil {
			t.Fatalf("protocol %q adapter = %+v, ok=%v", protocol, adapter, ok)
		}
	}
	missing, ok := DriverForProtocol(sdk.Protocol("missing-protocol"))
	if ok || missing.Protocol() != "missing-protocol" {
		t.Fatalf("unknown protocol lookup = %+v, %v", missing, ok)
	}
	if _, err := missing.Launch(DriverLaunch{}); err == nil {
		t.Fatal("unknown protocol accepted a launch")
	}
	if _, err := missing.ProbeCatalog(t.Context(), DriverProbe{}); err == nil {
		t.Fatal("unknown protocol accepted a probe")
	}
	if _, err := missing.ListHistory(t.Context(), DriverHistory{}); err == nil {
		t.Fatal("unknown protocol accepted a history listing")
	}
	if applied, err := missing.ArchiveNative(t.Context(), DriverArchive{}); err != nil || applied {
		t.Fatalf("unknown protocol archive = %v, %v", applied, err)
	}
	if _, _, err := missing.ResolveModelIdentity(ProviderSpec{Protocol: "missing-protocol"}, "model", nil); err == nil {
		t.Fatal("unknown protocol accepted a model identity")
	}
	if blocks := missing.EncodeImages([]sdk.ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}); blocks != nil {
		t.Fatalf("unknown protocol encoded images: %+v", blocks)
	}
}

func TestDriverAdapterLaunchUsesResolvedProtocol(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	for _, tc := range []struct {
		name, provider string
		config         map[string]any
	}{
		{"built-in", "mock", nil},
		{"derived alias", "work-mock", map[string]any{"extends": "mock"}},
		{"protocol override", "claude", map[string]any{"extends": "mock"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := StartProviderSession(LaunchConfig{
				Provider: tc.provider, ProviderConfig: tc.config, Cwd: t.TempDir(),
				FeatureValues: map[string]any{"fast_mode": true},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if _, ok := session.(*MockSession); !ok {
				t.Fatalf("session = %T, want the scripted mock-native adapter", session)
			}
		})
	}
}

func TestEffectiveProviderOptionsUsesResolvedProtocol(t *testing.T) {
	if _, err := EffectiveProviderOptions("pi", map[string]any{
		"extends": "codex", "options": map[string]any{"service_tier": true},
	}, nil); err == nil || !strings.Contains(err.Error(), `provider "pi" option service_tier`) {
		t.Fatalf("protocol override option error = %v", err)
	}
	for _, tc := range []struct {
		name, provider string
		config         map[string]any
		option         map[string]any
	}{
		{"opencode alias", "work-opencode", map[string]any{"extends": "opencode"}, map[string]any{"agent": true}},
		{"pi alias", "work-pi", map[string]any{"extends": "pi"}, map[string]any{"rpcTimeoutMs": 0}},
		{"muse alias", "work-muse", map[string]any{"extends": "muse"}, map[string]any{"unknown": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := EffectiveProviderOptions(tc.provider, map[string]any{"extends": tc.config["extends"], "options": tc.option}, nil); err == nil {
				t.Fatalf("alias accepted invalid %s options %#v", tc.name, tc.option)
			}
		})
	}
	options, err := EffectiveProviderOptions("claude", map[string]any{
		"extends": "codex", "options": map[string]any{"fast_mode": false},
	}, nil)
	if err != nil || options["service_tier"] != "default" || options["fast_mode"] != nil {
		t.Fatalf("codex normalization override = %#v, %v", options, err)
	}
}

func TestResolveModelIdentityUsesResolvedProtocol(t *testing.T) {
	for _, tc := range []struct {
		name, provider string
		config         map[string]any
		combined       string
		wantProvider   string
		wantModel      string
	}{
		{"omp alias", "work-omp", map[string]any{"extends": "omp"}, "vendor/model", "vendor", "model"},
		{"claude override", "claude", map[string]any{"extends": "omp"}, "vendor/model", "vendor", "model"},
		{"codex bare slash", "work-codex", map[string]any{"extends": "codex"}, "vendor/model", "", "vendor/model"},
		{"pi metadata", "work-pi", map[string]any{"extends": "pi"}, "bare-model", "", "bare-model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := requireProviderSpec(t, tc.provider, tc.config)
			var provider, model string
			var err error
			if tc.name == "pi metadata" {
				provider, model, err = spec.ResolveMetadataModel(tc.combined)
			} else {
				provider, model, err = spec.ResolveModelIdentity(tc.combined, nil)
			}
			if err != nil || provider != tc.wantProvider || model != tc.wantModel {
				t.Fatalf("identity = %q/%q, %v; want %q/%q", provider, model, err, tc.wantProvider, tc.wantModel)
			}
		})
	}
	t.Setenv("BYSPACE_NODE_ENV", "development")
	provider, model, err := GetProviderSpec("mock").ResolveMetadataModel("")
	if err != nil || model != "e2e-fast-stream" || provider != "mock" {
		t.Fatalf("mock metadata model = %q/%q, %v", provider, model, err)
	}
}

func TestArchiveNativeSessionUsesResolvedProtocol(t *testing.T) {
	exe := mustTestExecutable(t)
	helperEnv := func(failMethod string) []string {
		return append(os.Environ(), "BYSPACE_PROVIDER_HELPER=jsonrpc-error", "BYSPACE_PROVIDER_HELPER_FAIL_METHOD="+failMethod)
	}
	for _, tc := range []struct {
		name, provider string
		config         map[string]any
	}{
		{"built-in", "codex", map[string]any{"command": []any{exe}}},
		{"derived alias", "work-codex", map[string]any{"extends": "codex", "command": []any{exe}}},
		{"protocol override", "pi", map[string]any{"extends": "codex", "command": []any{exe}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := LaunchConfig{Provider: tc.provider, ProviderConfig: tc.config, Cwd: t.TempDir(), SessionHandle: "thread-1", Env: helperEnv("")}
			applied, err := ArchiveNativeSession(t.Context(), cfg)
			if err != nil || !applied {
				t.Fatalf("archive = %v, %v", applied, err)
			}
			applied, err = UnarchiveNativeSession(t.Context(), cfg)
			if err != nil || !applied {
				t.Fatalf("unarchive = %v, %v", applied, err)
			}
		})
	}
	cfg := LaunchConfig{
		Provider: "work-codex", ProviderConfig: map[string]any{"extends": "codex", "command": []any{exe}},
		Cwd: t.TempDir(), SessionHandle: "thread-1", Env: helperEnv("thread/archive"),
	}
	if applied, err := ArchiveNativeSession(t.Context(), cfg); err == nil || !applied {
		t.Fatalf("archive failure = %v, %v", applied, err)
	}
	unarchiveCfg := cfg
	unarchiveCfg.Env = helperEnv("thread/unarchive")
	if applied, err := UnarchiveNativeSession(t.Context(), unarchiveCfg); err == nil || !applied {
		t.Fatalf("unarchive failure = %v, %v", applied, err)
	}
	if applied, err := ArchiveNativeSession(t.Context(), LaunchConfig{Provider: "pi", ProviderConfig: map[string]any{"command": []any{exe}}, Cwd: t.TempDir(), SessionHandle: "thread-1"}); err != nil || applied {
		t.Fatalf("unsupported archive = %v, %v", applied, err)
	}
	blank := cfg
	blank.SessionHandle = ""
	if applied, err := ArchiveNativeSession(t.Context(), blank); err != nil || applied {
		t.Fatalf("blank handle archive = %v, %v", applied, err)
	}
}

func TestProbeProviderCatalogClaudeOverride(t *testing.T) {
	exe := mustTestExecutable(t)
	config := map[string]any{
		"extends": "claude", "label": "Work Claude",
		"command": []any{exe, "-test.run=TestProbeClaudeModelsUsesConfiguredCommandAndEnvironment", "--"},
		"env": map[string]any{
			"BYSPACE_TEST_CLAUDE_DISCOVERY_HELPER": "1",
			"CLAUDE_CONFIG_DIR":                    t.TempDir(),
		},
	}
	catalog, err := ProbeProviderCatalog(t.Context(), LaunchConfig{Provider: "work-claude", ProviderConfig: config, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if catalog.Error != "" || !catalog.ModelsProvided || len(catalog.Models) == 0 {
		t.Fatalf("catalog = %+v", catalog)
	}
	for _, model := range catalog.Models {
		if model.Provider != "work-claude" {
			t.Fatalf("model provider = %q, want resolved provider", model.Provider)
		}
	}
	missing := map[string]any{"extends": "claude", "command": []any{"synthetic-412-missing-claude"}, "env": map[string]any{"CLAUDE_CONFIG_DIR": t.TempDir()}}
	catalog, err = ProbeProviderCatalog(t.Context(), LaunchConfig{Provider: "work-claude", ProviderConfig: missing, Cwd: t.TempDir()})
	if err != nil || catalog.Error == "" {
		t.Fatalf("missing Claude launcher catalog = %+v, %v", catalog, err)
	}
}

func TestListProviderSessionsUsesResolvedProtocol(t *testing.T) {
	server := openCodeCatalogServer(t)
	sessions, err := ListProviderSessions(t.Context(), LaunchConfig{
		Provider: "work-opencode", ProviderConfig: map[string]any{"extends": "opencode", "label": "Work OpenCode", "command": []any{server.URL}},
		Cwd: t.TempDir(), Env: []string{"OPENCODE_SERVER_URL=", "OPENCODE_SERVER_PASSWORD="},
	}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %+v", sessions)
	}
	if sessions[0].ProviderHandleID != "ses_1" || sessions[0].Provider != "work-opencode" || sessions[0].ProviderLabel != "Work OpenCode" {
		t.Fatalf("session identity = %+v", sessions[0])
	}
	if _, err := ListProviderSessions(t.Context(), LaunchConfig{
		Provider: "team", ProviderConfig: map[string]any{"extends": "acp", "command": []any{"synthetic-412", ""}},
	}, 10); err == nil || !strings.Contains(err.Error(), "command[1]") {
		t.Fatalf("malformed launcher history error = %v", err)
	}
}

func TestDriverAdapterEncodesImagesByResolvedProtocol(t *testing.T) {
	image := []sdk.ImageContent{{Type: "image", Data: tinyPNGBase64, MimeType: "image/png"}}
	for _, tc := range []struct {
		name, provider string
		config         map[string]any
		wantType       string
		wantKey        string
	}{
		{"claude", "claude", nil, "image", "source"},
		{"claude alias", "work-claude", map[string]any{"extends": "claude"}, "image", "source"},
		{"codex override", "work-claude", map[string]any{"extends": "codex"}, "image", "url"},
		{"acp", "custom", map[string]any{"extends": "acp", "command": []any{"fixture"}}, "image", "data"},
		{"opencode", "opencode", nil, "file", "mime"},
		{"pi has no block encoder", "pi", nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := requireProviderSpec(t, tc.provider, tc.config)
			blocks := spec.EncodeImages(image)
			if tc.wantType == "" {
				if len(blocks) != 0 {
					t.Fatalf("blocks = %+v, want none", blocks)
				}
				return
			}
			if len(blocks) != 1 || blocks[0]["type"] != tc.wantType {
				t.Fatalf("blocks = %+v, want type %q", blocks, tc.wantType)
			}
			if _, ok := blocks[0][tc.wantKey]; !ok {
				t.Fatalf("blocks = %+v, missing wire key %q", blocks, tc.wantKey)
			}
			payload, err := json.Marshal(blocks[0])
			if err != nil || !strings.Contains(string(payload), tinyPNGBase64) {
				t.Fatalf("image payload = %s, %v", payload, err)
			}
		})
	}
}

var _ = context.Background
