package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestCodexIdentityEffectiveLaunchEnvironment(t *testing.T) {
	for _, reintroduce := range []bool{false, true} {
		t.Run(fmt.Sprint(reintroduce), func(t *testing.T) {
			noAmbient := providerfixture.InstallSentinels(t)
			srv := newAgentCreateTestServer(t)
			defer func() { _ = srv.Close(); noAmbient() }()
			peer := codexfixture.New(t, "byspace:work-codex", []map[string]any{{"id": "owned", "modelProvider": "byspace:work-codex"}})
			t.Setenv("BYSPACE_CODEX_REMOVED", "ambient")
			t.Setenv("OPENAI_BASE_URL", "https://ambient.invalid")
			base := peer.Config("codex")
			base["enabled"] = false
			base["unsetEnv"] = []any{"BYSPACE_CODEX_REMOVED", "OPENAI_BASE_URL", "OPENAI_API_KEY"}
			base["env"].(map[string]any)["OPENAI_API_KEY"] = "fixture-only-not-a-credential"
			delete(base["env"].(map[string]any), "OPENAI_BASE_URL")
			env := map[string]any{"OPENAI_BASE_URL": "https://gateway.invalid/v1", "OPENAI_API_KEY": ""}
			expected := map[string]any{"CODEX_HOME": peer.Home, "OPENAI_BASE_URL": "https://gateway.invalid/v1", "OPENAI_API_KEY": "", "BYSPACE_CODEX_REMOVED": nil}
			if reintroduce {
				env["OPENAI_API_KEY"] = "fixture-only-not-a-credential"
				expected["OPENAI_API_KEY"] = "fixture-only-not-a-credential"
				env["BYSPACE_CODEX_REMOVED"] = "reintroduced"
				expected["BYSPACE_CODEX_REMOVED"] = "reintroduced"
			}
			if runtime.GOOS == "windows" {
				env["codex_home"] = peer.Home
				env["openai_base_url"] = env["OPENAI_BASE_URL"]
				env["openai_api_key"] = env["OPENAI_API_KEY"]
				delete(env, "OPENAI_BASE_URL")
				delete(env, "OPENAI_API_KEY")
			}
			peer.ExpectEnvironment(t, expected)
			alias := map[string]any{"extends": "codex", "label": "Inherited Codex", "env": env}
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"codex": base, "work-codex": alias}}); err != nil {
				t.Fatal(err)
			}
			createTestAgent(t, srv, map[string]any{"config": map[string]any{"provider": "work-codex", "cwd": peer.Home, "model": "org/model", "providerOptions": map[string]any{"sandbox_mode": "read-only", "approval_policy": "on-request"}}})
			listed := sessionListPayload(t, srv, map[string]any{"providers": []any{"work-codex"}, "cwd": peer.Home})
			if len(listed["entries"].([]any)) != 1 || len(listed["providerErrors"].([]any)) != 0 {
				t.Fatalf("inherited listing = %#v", listed)
			}
			for _, req := range peer.Requests(t) {
				if req["method"] != "thread/start" {
					continue
				}
				params := req["params"].(map[string]any)
				if params["modelProvider"] != "byspace:work-codex" || params["config"].(map[string]any)["sandbox_mode"] != "read-only" {
					t.Fatalf("inherited native start = %#v", params)
				}
				definition := params["config"].(map[string]any)["model_providers"].(map[string]any)["byspace:work-codex"].(map[string]any)
				_, hasKey := definition["env_key"]
				_, hasAuth := definition["requires_openai_auth"]
				if hasKey != reintroduce || hasAuth != reintroduce {
					t.Fatalf("inherited key presence = %#v", definition)
				}
				encoded, err := json.Marshal(req)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(encoded), "fixture-only-not-a-credential") {
					t.Fatal("inherited key leaked into native request")
				}
			}
			if !reflect.DeepEqual(srv.store.LoadDaemonConfig()["providers"].(map[string]any)["work-codex"], alias) {
				t.Fatal("effective environment materialized into saved alias")
			}
		})
	}
}

func TestCodexIdentityRawSettingsRoundTrip(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newAgentCreateTestServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	peer := codexfixture.New(t, "", nil)
	t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
	config := peer.Config("work-codex")
	config["options"] = map[string]any{"nested": map[string]any{"enabled": false, "value": nil}, "model_providers": map[string]any{"local": map[string]any{"wire_api": "responses"}}}
	config["models"] = []any{map[string]any{"id": "org/model", "label": "Fixture model", "isDefault": true}}
	response := availabilityRPC(t, srv, t.Context(), "set_daemon_config_request", map[string]any{"config": map[string]any{"providers": map[string]any{"work-codex": config}}})
	if response["error"] != nil {
		t.Fatalf("Settings save failed: %#v", response)
	}
	response = availabilityRPC(t, srv, t.Context(), "get_daemon_config_request", nil)
	view := response["config"].(map[string]any)["providers"].(map[string]any)["work-codex"]
	if !reflect.DeepEqual(view, config) {
		t.Fatalf("raw Settings round-trip changed input: %#v", view)
	}
}

func TestCodexIdentityDaemonSelectionAndRestore(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newAgentCreateTestServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	peer := codexfixture.New(t, "byspace:work-codex", nil)
	t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
	config := peer.Config("work-codex")
	config["models"] = []any{map[string]any{"id": "org/model", "label": "Fixture model", "isDefault": true}, map[string]any{"id": "org/next", "label": "Fixture next"}}
	config["options"] = map[string]any{"nested": map[string]any{"enabled": false, "value": nil}}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"work-codex": config}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(srv.homeDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	metadata := srv.buildCatalog(srv.store.LoadDaemonConfig(), nil)
	found := false
	for _, entry := range metadata.entries {
		if entry["provider"] == "work-codex" {
			found = true
			encoded, _ := json.Marshal(entry["models"])
			if !strings.Contains(string(encoded), "org/model") || !strings.Contains(string(encoded), "org/next") {
				t.Fatalf("configured picker models missing: %s", encoded)
			}
		}
	}
	if !found {
		t.Fatal("configured provider missing from picker")
	}
	options := map[string]any{"sandbox_mode": "read-only", "approval_policy": "on-request", "features": map[string]any{"multi_agent_v2": true}}
	rec := createTestAgent(t, srv, map[string]any{"requestId": "codex-identity-create", "config": map[string]any{"provider": "work-codex", "cwd": peer.Home, "model": "org/model", "providerOptions": options}})
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "modelId": "org/next"}))
	if payload := responsePayload(t, sink); payload["accepted"] != true {
		t.Fatalf("model selection: %#v", payload)
	}
	loaded, err := srv.ensureAgentLoaded(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := loaded.session.Prompt(t.Context(), "Synthetic identity turn", nil); err != nil {
		t.Fatal(err)
	}
	if err := srv.detachAndCloseRuntime(rec.ID, loaded); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.ensureAgentLoaded(rec.ID); err != nil {
		t.Fatal(err)
	}
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Provider != "work-codex" || stored.Persistence.Provider != "work-codex" || *stored.Config.Model != "org/next" || !reflect.DeepEqual(stored.Config.ProviderOptions, options) {
		t.Fatalf("record identity/options changed: %#v", stored)
	}
	after, err := os.ReadFile(filepath.Join(srv.homeDir, "config.json"))
	if err != nil || string(before) != string(after) {
		t.Fatalf("launch changed raw Settings config: %v", err)
	}
	if !reflect.DeepEqual(srv.providerConfigFor("work-codex"), config) {
		t.Fatalf("Settings round-trip changed provider config: %#v", srv.providerConfigFor("work-codex"))
	}
	operations := make(map[string]bool)
	for _, req := range peer.Requests(t) {
		method := req["method"].(string)
		params := req["params"].(map[string]any)
		switch method {
		case "thread/start", "thread/resume":
			operations[method] = true
			if params["modelProvider"] != "byspace:work-codex" || params["config"].(map[string]any)["model_provider"] != "byspace:work-codex" {
				t.Fatalf("native %s lost identity: %#v", method, params)
			}
			if method == "thread/resume" && params["model"] != "org/next" {
				t.Fatalf("native restore lost selected model: %#v", params)
			}
		case "turn/start":
			operations[method] = true
			if params["model"] != "org/next" {
				t.Fatalf("native model selection: %#v", params)
			}
		}
	}
	if !reflect.DeepEqual(operations, map[string]bool{"thread/start": true, "thread/resume": true, "turn/start": true}) {
		t.Fatalf("native operations missing: %#v", operations)
	}
}

func TestCodexIdentityDaemonListImportAndMismatch(t *testing.T) {
	noAmbient := providerfixture.InstallSentinels(t)
	srv := newAgentCreateTestServer(t)
	defer func() { _ = srv.Close(); noAmbient() }()
	work := codexfixture.New(t, "byspace:work-codex", []map[string]any{{"id": "work-thread", "modelProvider": "byspace:work-codex", "preview": "Work session"}, {"id": "other-thread", "modelProvider": "byspace:other-codex"}})
	other := codexfixture.New(t, "byspace:work-codex", []map[string]any{{"id": "work-thread", "modelProvider": "byspace:work-codex"}, {"id": "other-thread", "modelProvider": "byspace:other-codex", "preview": "Other session"}})
	t.Setenv("WORK_CODEX_COMMAND", work.Command[0])
	t.Setenv("OTHER_CODEX_COMMAND", other.Command[0])
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"work-codex": work.Config("work-codex"), "other-codex": other.Config("other-codex")}}); err != nil {
		t.Fatal(err)
	}
	payload := sessionListPayload(t, srv, map[string]any{"providers": []any{"work-codex", "other-codex"}, "cwd": work.Home})
	rows := payload["entries"].([]any)
	if len(rows) != 2 || len(payload["providerErrors"].([]any)) != 0 {
		t.Fatalf("instance listing = %#v", payload)
	}
	ownership := make(map[string]string)
	importCwd := ""
	for _, raw := range rows {
		row := raw.(map[string]any)
		handle := row["providerHandleId"].(string)
		ownership[handle] = row["providerId"].(string)
		if row["providerId"] == "work-codex" {
			if handle != "work-thread" || row["cwd"] != work.Home {
				t.Fatalf("scoped Codex row = %#v, want cwd %q", row, work.Home)
			}
			importCwd = row["cwd"].(string)
		}
	}
	if !reflect.DeepEqual(ownership, map[string]string{"work-thread": "work-codex", "other-thread": "other-codex"}) {
		t.Fatalf("cross-instance ownership: %#v", ownership)
	}
	if importCwd == "" {
		t.Fatal("listing omitted the import cwd")
	}
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, request(t, map[string]any{"providerId": "work-codex", "providerHandleId": "work-thread", "cwd": importCwd}))
	status := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_resumed" {
		t.Fatalf("import = %#v", status)
	}
	agentID := status["agentId"].(string)
	loaded, err := srv.ensureAgentLoaded(agentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.session.Timeline()) != 1 || loaded.session.Timeline()[0].Item.Text != "Fixture history" {
		t.Fatalf("native history = %#v", loaded.session.Timeline())
	}
	filtered := sessionListPayload(t, srv, map[string]any{"providers": []any{"work-codex", "other-codex"}, "cwd": work.Home})
	if len(filtered["entries"].([]any)) != 1 || filtered["filteredAlreadyImportedCount"] != float64(1) {
		t.Fatalf("duplicate filtering crossed instances: %#v", filtered)
	}
	sink = &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, request(t, map[string]any{"providerId": "other-codex", "providerHandleId": "work-thread", "cwd": work.Home}))
	status = decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if status["status"] != "agent_create_failed" || !strings.Contains(status["error"].(string), "different provider instance") {
		t.Fatalf("foreign manual import = %#v", status)
	}
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 1 {
		t.Fatalf("failed import left phantom record: %d, %v", len(records), err)
	}
	srv.mu.Lock()
	runtimeCount := len(srv.agents)
	srv.mu.Unlock()
	if runtimeCount != 1 {
		t.Fatalf("failed import left phantom runtime: %d", runtimeCount)
	}
	for _, req := range other.Requests(t) {
		if req["method"] == "thread/resume" {
			t.Fatalf("foreign manual import resumed thread: %#v", req)
		}
	}
}
