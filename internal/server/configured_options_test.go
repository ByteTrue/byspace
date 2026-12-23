package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// The peer implements only the app-server requests these tests exercise. It never opens a
// socket, reads a native home or runs a tool. Unexpected requests fail instead of succeeding.
func TestConfiguredOptionsPeer(t *testing.T) {
	if os.Getenv("BYSPACE_OPTIONS_PEER") != "1" {
		return
	}
	if os.Getenv("BYSPACE_OPTIONS_PROTOCOL") == "claude" && os.Args[len(os.Args)-1] == "--version" {
		fmt.Println("2.1.284 (Claude Code)")
		os.Exit(0)
	}
	log, err := os.OpenFile(os.Getenv("BYSPACE_OPTIONS_LOG"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(70)
	}
	defer log.Close()
	marker, err := os.OpenFile(os.Getenv("BYSPACE_OPTIONS_LOG")+".launches", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(74)
	}
	_, _ = marker.WriteString("launch\n")
	_ = marker.Close()
	if os.Getenv("BYSPACE_OPTIONS_PROTOCOL") == "claude" {
		_ = json.NewEncoder(log).Encode(os.Args[1:])
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "controlled-claude", "slash_commands": []any{"controlled-command"}})
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			os.Exit(75)
		}
		os.Exit(0)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(71)
		}
		if req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"userAgent": "codex/0.143.0"}
		case "thread/start", "thread/resume":
			if err := json.NewEncoder(log).Encode(map[string]any{"method": req.Method, "params": req.Params}); err != nil {
				os.Exit(72)
			}
			config, _ := req.Params["config"].(map[string]any)
			if config["web_search"] == "invalid" {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"id": req.ID, "error": map[string]any{"code": -32602, "message": "web_search is not a supported native value"}})
				continue
			}
			result = map[string]any{"thread": map[string]any{"id": "options-thread", "turns": []any{}}}
		case "turn/start":
			if err := json.NewEncoder(log).Encode(map[string]any{"method": req.Method, "params": req.Params}); err != nil {
				os.Exit(72)
			}
			result = map[string]any{"turn": map[string]any{"id": "options-turn"}}
		case "model/list":
			result = map[string]any{"data": []any{map[string]any{"id": "native-model", "displayName": "Controlled model", "isDefault": true, "serviceTiers": []any{map[string]any{"id": "priority", "name": "Fast"}}}}}
		case "collaborationMode/list":
			result = map[string]any{"data": []any{map[string]any{"name": "Plan", "mode": "plan"}, map[string]any{"name": "Code", "mode": "code"}}}
		case "skills/list", "thread/items/list":
			result = map[string]any{"data": []any{}}
		case "mcpServerStatus/list":
			result = map[string]any{"data": []any{}}
		case "thread/read":
			result = map[string]any{"thread": map[string]any{"id": "options-thread", "turns": []any{}}}
		default:
			fmt.Fprintf(os.Stderr, "unexpected method %s\n", req.Method)
			os.Exit(73)
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"id": req.ID, "result": result})
		if req.Method == "turn/start" {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": "options-turn", "status": "completed"}}})
		}
	}
	os.Exit(0)
}

func configuredOptionsServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(exe) {
		t.Fatalf("fixture executable is not absolute: %q", exe)
	}
	if info, err := os.Stat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("fixture executable: %v", err)
	}
	home, cwd := t.TempDir(), t.TempDir()
	log := filepath.Join(home, "native-options.jsonl")
	if err := os.WriteFile(log, nil, 0600); err != nil {
		t.Fatal(err)
	}
	command := []any{exe, "-test.run=^TestConfiguredOptionsPeer$", "--"}
	nativeHome := filepath.Join(home, "codex")
	if err := os.Mkdir(nativeHome, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{cwd, log, nativeHome} {
		if !filepath.IsAbs(path) {
			t.Fatalf("fixture path is not absolute: %q", path)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	for _, arg := range command {
		if strings.TrimSpace(arg.(string)) == "" {
			t.Fatal("blank fixture argv")
		}
	}
	base := map[string]any{
		"enabled": false,
		"command": command,
		"env":     map[string]any{"BYSPACE_OPTIONS_PEER": "1", "BYSPACE_OPTIONS_LOG": log, "CODEX_HOME": nativeHome},
		"options": map[string]any{"model_provider": "fixture", "sandbox_mode": "read-only", "features": map[string]any{"multi_agent_v2": true, "network_proxy": true}},
	}
	alias := map[string]any{"extends": "codex", "label": "Controlled Codex", "options": map[string]any{"features": map[string]any{"network_proxy": false}}}
	entries := map[string]any{"codex": base, "configured-options": alias, "claude": map[string]any{"enabled": false}, "pi": map[string]any{"enabled": false}, "opencode": map[string]any{"enabled": false}}
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, cwd, log
}

func TestConfiguredOptionsClaudeDefaultAndDerivedDraft(t *testing.T) {
	for _, provider := range []string{"claude", "configured-claude"} {
		t.Run(provider, func(t *testing.T) {
			srv, cwd, log := configuredOptionsServer(t)
			config := srv.store.LoadDaemonConfig()
			entries := config["providers"].(map[string]any)
			fixture := entries["codex"].(map[string]any)
			env := fixture["env"].(map[string]any)
			entries["claude"] = map[string]any{"command": fixture["command"], "env": map[string]any{"BYSPACE_OPTIONS_PEER": "1", "BYSPACE_OPTIONS_PROTOCOL": "claude", "BYSPACE_OPTIONS_LOG": log, "CLAUDE_CONFIG_DIR": env["CODEX_HOME"]}, "options": map[string]any{"fast_mode": true, "independentUltracode": true, "ultracode": true, "settings": map[string]any{"sandbox": map[string]any{"enabled": true, "network": map[string]any{"allowedDomains": []any{"base.invalid"}}}}}}
			entries["configured-claude"] = map[string]any{"extends": "claude", "label": "Controlled Claude", "options": map[string]any{"settings": map[string]any{"sandbox": map[string]any{"network": map[string]any{"allowedDomains": []any{}}}}}}
			if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
				t.Fatal(err)
			}
			rawBefore, _ := json.Marshal(srv.store.LoadDaemonConfig())
			commands, failure := srv.listDraftCommands(t.Context(), map[string]any{"provider": provider, "cwd": cwd, "model": "claude-opus-4-7", "modeId": "default", "featureValues": map[string]any{"fast_mode": false, "ultracode": false}, "providerOptions": map[string]any{"settings": map[string]any{"sandbox": map[string]any{"enabled": false}}}})
			if failure != nil || len(commands) != 1 || commands[0].Name != "controlled-command" {
				t.Fatalf("controlled commands: %#v, %v", commands, failure)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var args []string
			if err := json.Unmarshal(data, &args); err != nil {
				t.Fatalf("argv %s: %v", data, err)
			}
			var settings map[string]any
			for i, arg := range args {
				if arg == "--settings" {
					if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
						t.Fatal(err)
					}
				}
				if arg == "--permission-mode" && args[i+1] != "default" {
					t.Fatal("options replaced explicit mode")
				}
				if arg == "--dangerously-skip-permissions" {
					t.Fatal("options elevated mode")
				}
			}
			if settings["fastMode"] != false || settings["ultracode"] != false {
				t.Fatalf("false reset lost: %#v", settings)
			}
			sandbox, _ := settings["sandbox"].(map[string]any)
			network, _ := sandbox["network"].(map[string]any)
			domains, _ := network["allowedDomains"].([]any)
			wantDomains := 1
			if provider != "claude" {
				wantDomains = 0
			}
			if sandbox["enabled"] != false || len(domains) != wantDomains {
				t.Fatalf("nested inheritance/reset lost: %#v", sandbox)
			}
			rawAfter, _ := json.Marshal(srv.store.LoadDaemonConfig())
			if string(rawBefore) != string(rawAfter) {
				t.Fatal("launch mutated raw provider preferences")
			}
		})
	}
}

func TestConfiguredOptionsRejectedBeforeLaunchAndCatalogIsolated(t *testing.T) {
	srv, cwd, log := configuredOptionsServer(t)
	raw, _ := json.Marshal(map[string]any{"config": map[string]any{"provider": "configured-options", "cwd": cwd, "providerOptions": map[string]any{"clientCapabilities": map[string]any{"terminal": true}}}})
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, raw)
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 0 {
		t.Fatalf("rejected options persisted: %v, %v", records, err)
	}
	if _, err := os.Stat(log + ".launches"); !os.IsNotExist(err) {
		t.Fatalf("rejected options spawned native peer: %v", err)
	}
	if !strings.Contains(strings.Join(sink.texts, "\n"), "owned by the host") {
		t.Fatalf("missing rejection: %v", sink.texts)
	}
	config := srv.store.LoadDaemonConfig()
	entries := config["providers"].(map[string]any)
	entries["bad-options"] = map[string]any{"extends": "codex", "options": map[string]any{"clientCapabilities": map[string]any{"terminal": true}}}
	entries["codex"].(map[string]any)["enabled"] = true
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	catalog := srv.buildProviderCatalogFor(t.Context(), config, cwd, []string{"bad-options", "codex"})
	statuses := map[string]any{}
	for _, entry := range catalog.entries {
		statuses[entry["provider"].(string)] = entry["status"]
	}
	if statuses["bad-options"] != "error" || statuses["codex"] != "ready" {
		t.Fatalf("one malformed provider suppressed valid discovery: %#v", statuses)
	}
}

func TestConfiguredOptionsNativeRejectionPreservesPreferences(t *testing.T) {
	srv, cwd, log := configuredOptionsServer(t)
	config := srv.store.LoadDaemonConfig()
	config["providers"].(map[string]any)["configured-options"].(map[string]any)["options"].(map[string]any)["web_search"] = "invalid"
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(srv.store.LoadDaemonConfig())
	raw, _ := json.Marshal(map[string]any{"config": map[string]any{"provider": "configured-options", "cwd": cwd}})
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, raw)
	if !strings.Contains(strings.Join(sink.texts, "\n"), "web_search is not a supported native value") {
		t.Fatalf("native rejection hidden: %v", sink.texts)
	}
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 0 {
		t.Fatalf("failed launch persisted: %v, %v", records, err)
	}
	after, _ := json.Marshal(srv.store.LoadDaemonConfig())
	if string(before) != string(after) {
		t.Fatal("native rejection rewrote configured preferences")
	}
	if data, err := os.ReadFile(log); err != nil || !strings.Contains(string(data), `"web_search":"invalid"`) {
		t.Fatalf("native value was dropped: %s, %v", data, err)
	}
}

func TestConfiguredOptionsNextTurnDefaultsAndReset(t *testing.T) {
	for _, reset := range []bool{false, true} {
		t.Run(fmt.Sprint(reset), func(t *testing.T) {
			srv, cwd, log := configuredOptionsServer(t)
			config := srv.store.LoadDaemonConfig()
			configured := config["providers"].(map[string]any)["codex"].(map[string]any)["options"].(map[string]any)
			configured["plan_mode"] = true
			configured["service_tier"] = "fast"
			if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
				t.Fatal(err)
			}
			features := map[string]any{}
			if reset {
				features["plan_mode"] = false
				features["service_tier"] = nil
			}
			raw, _ := json.Marshal(map[string]any{"config": map[string]any{"provider": "configured-options", "cwd": cwd, "model": "native-model", "featureValues": features}, "initialPrompt": "controlled turn"})
			sink := &recordingSink{}
			srv.handleCreateAgent(t.Context(), sink, raw)
			records, err := srv.store.ListAgents()
			if err != nil || len(records) != 1 {
				t.Fatalf("create: %v %v %v", records, err, sink.texts)
			}
			for _, feature := range srv.agentFeatureDefinitions(records[0]) {
				if feature.ID == "plan_mode" && feature.DefaultValue != !reset {
					t.Fatalf("snapshot feature default/reset = %#v", feature)
				}
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var turn map[string]any
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				var event struct {
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					t.Fatal(err)
				}
				if event.Method == "turn/start" {
					turn = event.Params
				}
				if config, _ := event.Params["config"].(map[string]any); config["plan_mode"] != nil {
					t.Fatal("BySpace control leaked into Codex native config")
				}
			}
			tier := "priority"
			if reset {
				tier = "default"
			}
			if turn["serviceTier"] != tier {
				t.Fatalf("tier default/reset lost: %#v", turn)
			}
			mode, _ := turn["collaborationMode"].(map[string]any)
			want := "plan"
			if reset {
				want = "code"
			}
			if mode["mode"] != want {
				t.Fatalf("plan default/reset not applied: %#v", turn)
			}
		})
	}
}

func TestConfiguredOptionsInheritedFeaturesStayRawAcrossResume(t *testing.T) {
	srv, cwd, log := configuredOptionsServer(t)
	config := srv.store.LoadDaemonConfig()
	defaults := config["providers"].(map[string]any)["codex"].(map[string]any)["options"].(map[string]any)
	defaults["plan_mode"] = true
	defaults["service_tier"] = "fast"
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"config": map[string]any{"provider": "configured-options", "cwd": cwd, "model": "native-model"}})
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, raw)
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 1 {
		t.Fatalf("create: %v %v %v", records, err, sink.texts)
	}
	if len(records[0].Config.FeatureValues) != 0 || len(records[0].Config.ProviderOptions) != 0 {
		t.Fatalf("inherited defaults became raw intent: %+v", records[0].Config)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	defaults["plan_mode"] = false
	if _, err := store.New(srv.homeDir).SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	restored := newIsolatedTestServer(t, srv.homeDir)
	mp, err := restored.ensureAgentLoaded(records[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := mp.session.Prompt(t.Context(), "controlled inherited options", nil); err != nil {
		t.Fatal(err)
	}
	turns := codexControlRequests(t, log, "turn/start")
	if len(turns) != 1 || turns[0]["serviceTier"] != "priority" || turns[0]["collaborationMode"].(map[string]any)["mode"] != "code" {
		t.Fatalf("resume froze old defaults: %v", turns)
	}
	saved, _ := store.New(srv.homeDir).GetAgent(records[0].ID)
	if len(saved.Config.FeatureValues) != 0 {
		t.Fatalf("resume materialized inherited controls: %v", saved.Config.FeatureValues)
	}
}

func TestConfiguredOptionsAcknowledgedResetReplacesOldAgentOptions(t *testing.T) {
	srv, cwd, log := configuredOptionsServer(t)
	own := map[string]any{"service_tier": "fast", "plan_mode": true}
	raw, _ := json.Marshal(map[string]any{"config": map[string]any{"provider": "configured-options", "cwd": cwd, "model": "native-model", "providerOptions": own}})
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, raw)
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 1 {
		t.Fatalf("create: %v %v %v", records, err, sink.texts)
	}
	before, _ := json.Marshal(records[0].Config.ProviderOptions)
	expected, _ := json.Marshal(own)
	if string(before) != string(expected) {
		t.Fatalf("launch rewrote raw Agent options: %s", before)
	}
	sink = &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": records[0].ID, "config": map[string]any{"featureValues": map[string]any{"service_tier": nil, "plan_mode": nil}}}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatalf("null reset: %v", responsePayload(t, sink))
	}
	saved, _ := store.New(srv.homeDir).GetAgent(records[0].ID)
	if saved.Config.ProviderOptions["service_tier"] != "default" || saved.Config.ProviderOptions["plan_mode"] != false {
		t.Fatalf("acknowledged reset left stronger stale intent: %+v", saved.Config)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	restored := newIsolatedTestServer(t, srv.homeDir)
	mp, err := restored.ensureAgentLoaded(records[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := mp.session.Prompt(t.Context(), "controlled reset", nil); err != nil {
		t.Fatal(err)
	}
	turns := codexControlRequests(t, log, "turn/start")
	if len(turns) != 1 || turns[0]["serviceTier"] != "default" || turns[0]["collaborationMode"].(map[string]any)["mode"] != "code" {
		t.Fatalf("resume resurrected old selection: %v", turns)
	}
}

func TestConfiguredOptionsCreateResumeAndRawPreferences(t *testing.T) {
	srv, cwd, log := configuredOptionsServer(t)
	own := map[string]any{"features": map[string]any{"multi_agent_v2": false}}
	raw, err := json.Marshal(map[string]any{"requestId": "create-options", "config": map[string]any{"provider": "configured-options", "cwd": cwd, "model": "native-model", "providerOptions": own}})
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleCreateAgent(t.Context(), sink, raw)
	records, err := srv.store.ListAgents()
	if err != nil || len(records) != 1 {
		t.Fatalf("create records: %#v, %v; responses %v", records, err, sink.texts)
	}
	rec := records[0]
	saved, _ := json.Marshal(rec.Config.ProviderOptions)
	expected, _ := json.Marshal(own)
	if string(saved) != string(expected) {
		t.Fatalf("effective options leaked into preferences: %s", saved)
	}
	snapshot := srv.buildAgentSnapshotPayload(rec)
	visible, _ := json.Marshal(snapshot["providerOptions"])
	if string(visible) != string(expected) {
		t.Fatalf("snapshot changed preference intent: %s", visible)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	updated := srv.store.LoadDaemonConfig()
	oldHash := providerCatalogConfigHash(updated, "")
	updated["providers"].(map[string]any)["configured-options"].(map[string]any)["options"].(map[string]any)["features"].(map[string]any)["network_proxy"] = true
	if _, err := srv.store.SaveDaemonConfigChecked(updated); err != nil {
		t.Fatal(err)
	}
	if oldHash == providerCatalogConfigHash(updated, "") {
		t.Fatal("option change did not invalidate catalog identity")
	}
	restored, err := New(isolatedServerOptions(t, Options{HomeDir: srv.homeDir, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if _, err := restored.ensureAgentLoaded(rec.ID); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected start and resume, got %s", data)
	}
	for i, line := range lines {
		var event struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Method != []string{"thread/start", "thread/resume"}[i] {
			t.Fatalf("unexpected native operation %s", event.Method)
		}
		if event.Params["modelProvider"] != "fixture" || event.Params["model"] != "native-model" {
			t.Fatalf("model identity lost on %s: %#v", event.Method, event.Params)
		}
		config, _ := event.Params["config"].(map[string]any)
		if _, leaked := config["modelProvider"]; leaked {
			t.Fatalf("host selector leaked into native config: %#v", config)
		}
		if _, leaked := config["model_provider"]; leaked {
			t.Fatalf("identity selector overwrote owned native namespace: %#v", config)
		}
		features, _ := config["features"].(map[string]any)
		if config["sandbox_mode"] != "read-only" || features["network_proxy"] != (i == 1) || features["multi_agent_v2"] != false {
			t.Fatalf("effective options lost on %s: %#v", event.Method, event.Params)
		}
	}
}

func TestConfiguredOptionsDraftUsesEffectiveNativeOptions(t *testing.T) {
	srv, cwd, log := configuredOptionsServer(t)
	before, _ := json.Marshal(srv.store.LoadDaemonConfig())
	_, failure := srv.listDraftCommands(t.Context(), map[string]any{"provider": "configured-options", "model": "native-model", "cwd": cwd, "providerOptions": map[string]any{"features": map[string]any{"multi_agent_v2": nil}}})
	if failure != nil {
		t.Fatalf("draft commands: %v", failure)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var launch struct {
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(data, &launch); err != nil {
		t.Fatalf("native launch %q: %v", data, err)
	}
	if launch.Params["modelProvider"] != "fixture" {
		t.Fatalf("model identity ignored defaults: %#v", launch.Params)
	}
	config, _ := launch.Params["config"].(map[string]any)
	features, _ := config["features"].(map[string]any)
	if config["sandbox_mode"] != "read-only" || features["network_proxy"] != false {
		t.Fatalf("missing inherited options: %#v", config)
	}
	value, present := features["multi_agent_v2"]
	if !present || value != nil {
		t.Fatalf("explicit nested null lost: %#v", features)
	}
	after, _ := json.Marshal(srv.store.LoadDaemonConfig())
	if string(before) != string(after) {
		t.Fatal("draft mutated saved preferences")
	}
}
