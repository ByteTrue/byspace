package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func requireCodexFixtureFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() {
		t.Fatalf("fixture must be an absolute regular file: %q (%v)", path, err)
	}
}

func buildCodexControlPeer(t *testing.T) string {
	t.Helper()
	compiler, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	compiler, err = filepath.Abs(compiler)
	if err != nil {
		t.Fatal(err)
	}
	requireCodexFixtureFile(t, compiler)
	source, err := filepath.Abs("../agent/providers/testdata/codex-controls/main.go")
	if err != nil {
		t.Fatal(err)
	}
	requireCodexFixtureFile(t, source)
	binary := filepath.Join(t.TempDir(), "codex-controls.exe")
	argv := []string{"build", "-o", binary, source}
	for _, arg := range argv {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank fixture argv")
		}
	}
	if output, err := exec.Command(compiler, argv...).CombinedOutput(); err != nil {
		t.Fatalf("build controlled peer: %v\n%s", err, output)
	}
	requireCodexFixtureFile(t, binary)
	return binary
}

func codexControlServer(t *testing.T, binary, provider string, features map[string]any, version string, optionLayers ...map[string]any) (*Server, *managedAgent, string) {
	t.Helper()
	requireCodexFixtureFile(t, binary)
	home := t.TempDir()
	capture := filepath.Join(home, "wire.jsonl")
	if err := os.WriteFile(capture, nil, 0600); err != nil {
		t.Fatal(err)
	}
	requireCodexFixtureFile(t, capture)
	entry := map[string]any{"command": []any{binary}, "enabled": true, "env": map[string]any{"CODEX_HOME": home, "CODEX_CONTROL_CAPTURE": capture, "CODEX_CONTROL_VERSION": version}}
	if provider != "codex" {
		entry["extends"] = "codex"
	}
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{provider: entry}}); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, home)
	rec := coldAgent(t, srv, "agt_codex_tiers", provider)
	model := "vendor/model-a"
	rec.Config = &store.AgentConfig{Model: &model, FeatureValues: features, ProviderOptions: map[string]any{"approval_policy": "untrusted", "sandbox_mode": "read-only", "native_extension": map[string]any{"kept": true}}}
	for _, layer := range optionLayers {
		for key, value := range layer {
			rec.Config.ProviderOptions[key] = value
		}
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	srv.agentPersistence.Wait()
	return srv, mp, capture
}

func codexControlRequests(t *testing.T, path, method string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var requests []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var req map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		if req["method"] == method {
			requests = append(requests, req["params"].(map[string]any))
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return requests
}

func TestCodexLiveControlsRejectWithoutChangingNextTurn(t *testing.T) {
	binary := buildCodexControlPeer(t)
	srv, mp, capture := codexControlServer(t, binary, "derived-codex", map[string]any{"service_tier": "default", "plan_mode": false}, "0.155.0")
	id := mp.recordSnapshot().ID
	for _, tc := range []struct {
		name   string
		config map[string]any
	}{
		{"unavailable tier", map[string]any{"featureValues": map[string]any{"service_tier": "flex"}}},
		{"malformed tier", map[string]any{"featureValues": map[string]any{"service_tier": true}}},
		{"malformed Plan", map[string]any{"featureValues": map[string]any{"plan_mode": "true"}}},
		{"unknown setting", map[string]any{"featureValues": map[string]any{"unknown": true}}},
		{"approval authority", map[string]any{"featureValues": map[string]any{"approval_policy": "never", "plan_mode": true}}},
		{"sandbox authority", map[string]any{"featureValues": map[string]any{"sandbox_mode": "danger-full-access"}}},
		{"unknown mode", map[string]any{"modeId": "invented"}},
		{"unsupported thinking", map[string]any{"thinkingOptionId": "xhigh"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, err := store.New(srv.homeDir).GetAgent(id)
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": id, "config": tc.config}))
			if responsePayload(t, sink)["accepted"] != false {
				t.Fatalf("invalid control accepted: %v", responsePayload(t, sink))
			}
			after, err := store.New(srv.homeDir).GetAgent(id)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before.Config, after.Config) {
				t.Fatalf("rejected control persisted: before=%+v after=%+v", before.Config, after.Config)
			}
		})
	}
	sink := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": id, "config": map[string]any{"modelId": "vendor/model-b", "thinkingOptionId": "high", "modeId": "full-access", "featureValues": map[string]any{"service_tier": "fast", "plan_mode": true}}}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	if err := mp.session.Prompt(t.Context(), "next turn controls", nil); err != nil {
		t.Fatal(err)
	}
	turns := codexControlRequests(t, capture, "turn/start")
	if len(turns) != 1 || turns[0]["serviceTier"] != "priority" || turns[0]["effort"] != "high" || turns[0]["model"] != "vendor/model-b" {
		t.Fatalf("native turn=%v", turns)
	}
	collab := turns[0]["collaborationMode"].(map[string]any)
	if collab["mode"] != "plan" || collab["settings"].(map[string]any)["reasoning_effort"] != "high" {
		t.Fatalf("collaboration=%v", collab)
	}
	if _, ok := turns[0]["approvalPolicy"]; ok || turns[0]["sandboxPolicy"].(map[string]any)["type"] != "readOnly" || turns[0]["approvalsReviewer"] != "user" {
		t.Fatalf("pinned policy lost: %v", turns[0])
	}
	saved, _ := store.New(srv.homeDir).GetAgent(id)
	if saved.Config.FeatureValues["service_tier"] != "priority" || saved.Config.FeatureValues["plan_mode"] != true {
		t.Fatalf("effective saved config=%+v", saved.Config)
	}
	// Controls only select the following turn: never steer or rewrite the running turn.
	sink = &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": id, "config": map[string]any{"thinkingOptionId": nil, "modeId": "auto", "featureValues": map[string]any{"service_tier": "default", "plan_mode": false}}}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	if len(codexControlRequests(t, capture, "turn/start")) != 1 || len(codexControlRequests(t, capture, "turn/steer")) != 0 {
		t.Fatal("control mutated active turn")
	}
	if err := mp.session.Abort(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := mp.session.Prompt(t.Context(), "reset controls on the following turn", nil); err != nil {
		t.Fatal(err)
	}
	turns = codexControlRequests(t, capture, "turn/start")
	if len(turns) != 2 || turns[1]["serviceTier"] != "default" || turns[1]["effort"] != nil || turns[1]["collaborationMode"].(map[string]any)["mode"] != "default" {
		t.Fatalf("reset turn=%v", turns)
	}
}

func TestCodexFastAliasPrefersExactTier(t *testing.T) {
	binary := buildCodexControlPeer(t)
	srv, mp, _ := codexControlServer(t, binary, "codex", nil, "0.156.0")
	sink := &recordingSink{}
	srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "config": map[string]any{"modelId": "vendor/exact-fast", "featureValues": map[string]any{"service_tier": "fast"}}}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	saved, _ := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if saved.Config.FeatureValues["service_tier"] != "fast" {
		t.Fatalf("Fast label displaced exact native id: %+v", saved.Config)
	}
}

func TestCodexAutoReviewRequiresNativeCapability(t *testing.T) {
	binary := buildCodexControlPeer(t)
	for _, version := range []string{"0.114.0", "0.156.0"} {
		t.Run(version, func(t *testing.T) {
			srv, mp, _ := codexControlServer(t, binary, "derived-codex", nil, version)
			sink := &recordingSink{}
			srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"agentId": mp.recordSnapshot().ID, "modeId": "auto-review"}))
			if responsePayload(t, sink)["accepted"] != (version == "0.156.0") {
				t.Fatal(responsePayload(t, sink))
			}
		})
	}
}

func TestCodexAgentOptionsOutrankLegacyFeatures(t *testing.T) {
	binary := buildCodexControlPeer(t)
	for _, features := range []map[string]any{nil, {"service_tier": "default", "plan_mode": false}, {"fast_mode": false, "plan_mode": false}} {
		srv, mp, capture := codexControlServer(t, binary, "derived-codex", features, "0.156.0", map[string]any{"service_tier": "priority", "plan_mode": true})
		want := "priority"
		saved, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
		if err != nil {
			t.Fatal(err)
		}
		if saved.Config.ProviderOptions["service_tier"] != "priority" || saved.Config.ProviderOptions["plan_mode"] != true {
			t.Fatalf("raw Agent option intent changed: %+v", saved.Config)
		}
		for _, feature := range srv.agentFeatureDefinitions(mp.recordSnapshot()) {
			if feature.ID == "service_tier" && feature.DefaultValue != want {
				t.Fatalf("effective tier=%v", feature)
			}
		}
		if err := mp.session.Prompt(t.Context(), "controlled defaults", nil); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{"thread/start", "turn/start"} {
			requests := codexControlRequests(t, capture, method)
			if len(requests) != 1 {
				t.Fatalf("%s requests=%v", method, requests)
			}
			config := requests[0]["config"].(map[string]any)
			if _, found := config["service_tier"]; found {
				t.Fatalf("composer-only speed leaked into native config: %v", config)
			}
			if _, found := config["plan_mode"]; found {
				t.Fatalf("composer-only Plan leaked into native config: %v", config)
			}
			if config["native_extension"].(map[string]any)["kept"] != true {
				t.Fatal("native options were lost")
			}
		}
		turn := codexControlRequests(t, capture, "turn/start")[0]
		if turn["serviceTier"] != want {
			t.Fatalf("native effective speed=%v", turn)
		}
	}
}

func TestCodexLegacyLaunchSelectionUsesNativeFastAlias(t *testing.T) {
	binary := buildCodexControlPeer(t)
	srv, mp, _ := codexControlServer(t, binary, "derived-codex", nil, "0.156.0")
	model := "vendor/model-a"
	for _, legacy := range []map[string]any{{"fast_mode": true, "plan_mode": true}, {"service_tier": "fast", "plan_mode": true}} {
		cfg := &createAgentConfig{}
		selection := &launchSelection{Provider: new("derived-codex"), Model: &model, FeatureValues: legacy}
		if err := srv.prepareAgentLaunch(t.Context(), cfg, "", selection, mp.recordSnapshot().Cwd, "", ""); err != nil {
			t.Fatal(err)
		}
		if cfg.FeatureValues["service_tier"] != "priority" || cfg.FeatureValues["plan_mode"] != true {
			t.Fatalf("legacy selection=%v", cfg.FeatureValues)
		}
		if _, ok := legacy["service_tier"]; ok && legacy["service_tier"] != "fast" {
			t.Fatal("launch mutated the saved profile")
		}
	}
}

func TestCodexCapabilitiesAndControlOwnership(t *testing.T) {
	binary := buildCodexControlPeer(t)
	for _, version := range []string{"0.155.0", "0.156.0", "unknown"} {
		t.Run(version, func(t *testing.T) {
			srv, mp, capture := codexControlServer(t, binary, "derived-codex", map[string]any{"fast_mode": true}, version)
			id := mp.recordSnapshot().ID
			sink := &recordingSink{}
			srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": id, "modelId": "unknown/nested/model"}))
			if responsePayload(t, sink)["accepted"] != true {
				t.Fatal(responsePayload(t, sink))
			}
			sink = &recordingSink{}
			srv.handleAgentParityOps(t.Context(), sink, "agent.feature.set.request", request(t, map[string]any{"agentId": id, "featureId": "service_tier", "value": "flex"}))
			if responsePayload(t, sink)["accepted"] != (version == "0.156.0") {
				t.Fatal(responsePayload(t, sink))
			}
			features := srv.agentFeatureDefinitions(mp.recordSnapshot())
			var hasFlex bool
			for _, feature := range features {
				for _, option := range feature.Options {
					if option.ID == "flex" {
						hasFlex = true
					}
				}
			}
			if hasFlex != (version == "0.156.0") {
				t.Fatalf("picker and native availability disagree: %+v", features)
			}
			rec, err := store.New(srv.homeDir).GetAgent(id)
			if err != nil {
				t.Fatal(err)
			}
			archived := "2026-01-01T00:00:00Z"
			rec.ArchivedAt = &archived
			if err := srv.store.UpsertAgent(*rec); err != nil {
				t.Fatal(err)
			}
			sink = &recordingSink{}
			srv.handleAgentParityOps(t.Context(), sink, "agent.feature.set.request", request(t, map[string]any{"agentId": id, "featureId": "service_tier", "value": "default"}))
			if responsePayload(t, sink)["accepted"] != false {
				t.Fatal("archived owner accepted a control")
			}
			saved, _ := store.New(srv.homeDir).GetAgent(id)
			if saved.ArchivedAt == nil || !reflect.DeepEqual(saved.Config, rec.Config) {
				t.Fatal("stale owner overwrote archived controls")
			}
			if len(codexControlRequests(t, capture, "turn/start")) != 0 {
				t.Fatal("settings started a turn")
			}
		})
	}
}

func TestCodexAgentOptionSafetyDowngradeSurvivesResume(t *testing.T) {
	binary := buildCodexControlPeer(t)
	srv, mp, capture := codexControlServer(t, binary, "derived-codex", nil, "0.155.0", map[string]any{"service_tier": "fast"})
	id := mp.recordSnapshot().ID
	original, _ := store.New(srv.homeDir).GetAgent(id)
	if original.Config.ProviderOptions["service_tier"] != "fast" || len(original.Config.FeatureValues) != 0 {
		t.Fatalf("opening materialized effective preferences: %+v", original.Config)
	}
	sink := &recordingSink{}
	srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": id, "modelId": "vendor/slow"}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	saved, _ := store.New(srv.homeDir).GetAgent(id)
	if saved.Config.ProviderOptions["service_tier"] != "default" || saved.Config.FeatureValues["service_tier"] != "default" {
		t.Fatalf("safety downgrade left stale paid intent: %+v", saved.Config)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	restored := newIsolatedTestServer(t, srv.homeDir)
	reloaded, err := restored.ensureAgentLoaded(id)
	if err != nil {
		t.Fatal(err)
	}
	sink = &recordingSink{}
	restored.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": id, "modelId": "vendor/model-a"}))
	if responsePayload(t, sink)["accepted"] != true {
		t.Fatal(responsePayload(t, sink))
	}
	if err := reloaded.session.Prompt(t.Context(), "controlled safety restore", nil); err != nil {
		t.Fatal(err)
	}
	turns := codexControlRequests(t, capture, "turn/start")
	if len(turns) != 1 || turns[0]["serviceTier"] != "default" {
		t.Fatalf("paid tier resurrected: %v", turns)
	}
}

func TestCodexTierControlsPersistEffectiveModelSwitch(t *testing.T) {
	binary := buildCodexControlPeer(t)
	for _, provider := range []string{"codex", "derived-codex"} {
		t.Run(provider, func(t *testing.T) {
			srv, mp, capture := codexControlServer(t, binary, provider, map[string]any{"service_tier": "fast", "plan_mode": true}, "0.155.0")
			id := mp.recordSnapshot().ID
			assertTier := func(want string) {
				t.Helper()
				saved, err := store.New(srv.homeDir).GetAgent(id)
				if err != nil {
					t.Fatal(err)
				}
				if saved.Config.FeatureValues["service_tier"] != want || saved.Config.FeatureValues["plan_mode"] != true {
					t.Fatalf("effective features = %v, want tier %s with Plan", saved.Config.FeatureValues, want)
				}
				if saved.Config.ProviderOptions["approval_policy"] != "untrusted" {
					t.Fatal("approval authority changed")
				}
			}
			assertTier("priority")
			features := srv.agentFeatureDefinitions(mp.recordSnapshot())
			var speed bool
			for _, feature := range features {
				if feature.ID == "service_tier" {
					speed = true
				}
			}
			if !speed {
				t.Fatalf("native Speed control missing: %+v", features)
			}
			for _, selection := range []struct{ model, tier string }{{"vendor/model-b", "priority"}, {"vendor/slow", "default"}, {"vendor/model-a", "default"}} {
				sink := &recordingSink{}
				srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": id, "modelId": selection.model}))
				if responsePayload(t, sink)["accepted"] != true {
					t.Fatal(responsePayload(t, sink))
				}
				assertTier(selection.tier)
			}
			if err := mp.session.Prompt(t.Context(), "controlled next turn", nil); err != nil {
				t.Fatal(err)
			}
			turns := codexControlRequests(t, capture, "turn/start")
			if len(turns) != 1 || turns[0]["model"] != "vendor/model-a" || turns[0]["serviceTier"] != "default" {
				t.Fatalf("turns=%v", turns)
			}
			if _, exists := turns[0]["approvalPolicy"]; exists {
				t.Fatalf("mode replaced pinned approval: %v", turns[0])
			}
			expected := map[string]any{"type": "readOnly"}
			if !reflect.DeepEqual(turns[0]["sandboxPolicy"], expected) {
				t.Fatalf("sandbox=%v", turns[0]["sandboxPolicy"])
			}
			home := srv.homeDir
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
			restored := newIsolatedTestServer(t, home)
			reloaded, err := restored.ensureAgentLoaded(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := reloaded.session.Prompt(t.Context(), "cold restored controls", nil); err != nil {
				t.Fatal(err)
			}
			resumes := codexControlRequests(t, capture, "thread/resume")
			turns = codexControlRequests(t, capture, "turn/start")
			if len(resumes) != 1 || resumes[0]["threadId"] != "controlled-thread" || len(turns) != 2 || turns[1]["serviceTier"] != "default" || turns[1]["model"] != "vendor/model-a" {
				t.Fatalf("cold restore resumes=%v turns=%v", resumes, turns)
			}
		})
	}
}

// Opening a saved configuration canonicalizes explicit feature preferences in the
// durable record without replacing unrelated fields or another record owner.
func TestCodexPreparedEffectiveFeaturesRespectNewerDurableState(t *testing.T) {
	binary := buildCodexControlPeer(t)
	// Both a launch that canonicalizes a tier and one that needs no write
	// must still own the session when preparation finishes.
	for _, tier := range []string{"fast", "priority"} {
		t.Run(tier, func(t *testing.T) { checkPreparedCodexOwner(t, binary, tier) })
	}
}

func checkPreparedCodexOwner(t *testing.T, binary, tier string) {
	t.Helper()
	update := func(fn func(*store.AgentRecord)) func(*Server, string) error {
		return func(srv *Server, id string) error {
			_, updated, err := srv.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
				fn(rec)
				return true
			})
			if err != nil {
				return err
			}
			if !updated {
				return errors.New("durable update did not apply")
			}
			return nil
		}
	}
	for _, tc := range []struct {
		name     string
		mutate   func(*Server, string) error
		wantLoad bool
		verify   func(t *testing.T, saved, live *store.AgentRecord)
	}{
		{
			name: "newer durable title",
			mutate: update(func(rec *store.AgentRecord) {
				title := "newer durable title"
				rec.Title = &title
			}),
			wantLoad: true,
			verify: func(t *testing.T, saved, live *store.AgentRecord) {
				if saved.Title == nil || *saved.Title != "newer durable title" {
					t.Fatalf("durable title = %v, want newer durable title", saved.Title)
				}
				if live.Title == nil || *live.Title != "newer durable title" {
					t.Fatalf("live title = %v, want newer durable title", live.Title)
				}
				if saved.Config.FeatureValues["service_tier"] != "priority" || saved.Config.FeatureValues["plan_mode"] != true {
					t.Fatalf("effective features = %v, want priority with Plan", saved.Config.FeatureValues)
				}
				if live.Config.FeatureValues["service_tier"] != "priority" || live.Config.FeatureValues["plan_mode"] != true {
					t.Fatalf("live effective features = %v, want priority with Plan", live.Config.FeatureValues)
				}
				if saved.Config.ProviderOptions["approval_policy"] != "untrusted" || live.Config.ProviderOptions["approval_policy"] != "untrusted" {
					t.Fatalf("provider options lost: durable=%v live=%v", saved.Config.ProviderOptions, live.Config.ProviderOptions)
				}
			},
		},
		{
			name: "different owner",
			mutate: update(func(rec *store.AgentRecord) {
				rec.Provider = "other-owner"
				rec.Config.FeatureValues = map[string]any{"service_tier": "default", "plan_mode": false}
			}),
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved.Provider != "other-owner" || saved.Config.FeatureValues["service_tier"] != "default" || saved.Config.FeatureValues["plan_mode"] != false {
					t.Fatalf("stale prepare overwrote another owner: provider=%s config=%+v", saved.Provider, saved.Config)
				}
			},
		},
		{
			name: "same provider different native session",
			mutate: update(func(rec *store.AgentRecord) {
				rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "other-thread", NativeHandle: "other-thread"}
			}),
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved.Persistence == nil || saved.Persistence.SessionID != "other-thread" || saved.Persistence.NativeHandle != "other-thread" {
					t.Fatalf("stale prepare replaced native session: %+v", saved.Persistence)
				}
				if saved.Config.FeatureValues["service_tier"] != tier || saved.Config.FeatureValues["plan_mode"] != true {
					t.Fatalf("stale prepare rewrote another native session's features: %+v", saved.Config.FeatureValues)
				}
			},
		},
		{
			name: "archived",
			mutate: update(func(rec *store.AgentRecord) {
				archived := "2026-01-02T00:00:00Z"
				rec.ArchivedAt = &archived
			}),
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved.ArchivedAt == nil || saved.Config.FeatureValues["service_tier"] != tier || saved.Config.FeatureValues["plan_mode"] != true {
					t.Fatalf("stale prepare changed archived record: archived=%v config=%+v", saved.ArchivedAt, saved.Config)
				}
			},
		},
		{
			name: "deleted",
			mutate: func(srv *Server, id string) error {
				return srv.store.DeleteAgent(id)
			},
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved != nil {
					t.Fatalf("stale prepare recreated deleted record: %+v", saved)
				}
			},
		},
		{
			name: "controlled feature values changed",
			mutate: update(func(rec *store.AgentRecord) {
				rec.Config.FeatureValues = map[string]any{"service_tier": "default", "plan_mode": false}
			}),
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved.Config.FeatureValues["service_tier"] != "default" || saved.Config.FeatureValues["plan_mode"] != false {
					t.Fatalf("stale prepare overwrote changed features: %+v", saved.Config.FeatureValues)
				}
			},
		},
		{
			name: "model changed during native load",
			mutate: update(func(rec *store.AgentRecord) {
				model := "vendor/model-b"
				rec.Config.Model = &model
			}),
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved.Config.Model == nil || *saved.Config.Model != "vendor/model-b" || saved.Config.FeatureValues["service_tier"] != tier {
					t.Fatalf("stale preparation changed launch settings: %+v", saved.Config)
				}
			},
		},
		{
			name: "controlled provider options changed",
			mutate: update(func(rec *store.AgentRecord) {
				rec.Config.ProviderOptions["approval_policy"] = "on-request"
			}),
			verify: func(t *testing.T, saved, _ *store.AgentRecord) {
				if saved.Config.ProviderOptions["approval_policy"] != "on-request" || saved.Provider != "codex" {
					t.Fatalf("stale prepare overwrote changed options: provider=%s options=%+v", saved.Provider, saved.Config.ProviderOptions)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, mp, _ := codexControlServer(t, binary, "codex", map[string]any{"service_tier": "fast", "plan_mode": true}, "0.155.0")
			id := mp.recordSnapshot().ID
			home := srv.homeDir
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
			_, updated, err := store.New(home).UpdateAgent(id, func(rec *store.AgentRecord) bool {
				title := "original durable title"
				rec.Title = &title
				rec.Config.FeatureValues = map[string]any{"service_tier": tier, "plan_mode": true}
				return true
			})
			if err != nil || !updated {
				t.Fatalf("reset durable record: updated=%t err=%v", updated, err)
			}
			restored := newIsolatedTestServer(t, home)
			mutated := false
			var prepared providers.ManagedSession
			restored.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				sess, err := providers.StartProviderSession(cfg)
				if err != nil {
					return nil, err
				}
				prepared = sess
				if err := tc.mutate(restored, id); err != nil {
					_ = sess.Close()
					return nil, errors.Join(errors.New("mutate durable record during preparation"), err)
				}
				mutated = true
				return sess, nil
			}
			loaded, loadErr := restored.ensureAgentLoaded(id)
			if !mutated {
				t.Fatal("provider preparation did not run")
			}
			if tc.wantLoad {
				if loadErr != nil {
					t.Fatal(loadErr)
				}
				if loaded == nil {
					t.Fatal("restored agent is nil")
				}
				live := loaded.recordSnapshot()
				saved, err := store.New(home).GetAgent(id)
				if err != nil || saved == nil {
					t.Fatalf("reload durable record: saved=%+v err=%v", saved, err)
				}
				tc.verify(t, saved, &live)
				return
			}
			if loadErr == nil || loaded != nil {
				t.Fatalf("stale prepared session loaded: mp=%v err=%v", loaded, loadErr)
			}
			restored.mu.Lock()
			registered := restored.agents[id]
			restored.mu.Unlock()
			if registered != nil {
				t.Fatal("stale prepared session was published as the current owner")
			}
			if prepared == nil || prepared.Status() != "closed" {
				t.Fatalf("rejected prepared session was not closed: %v", prepared)
			}
			saved, err := store.New(home).GetAgent(id)
			if err != nil {
				t.Fatal(err)
			}
			tc.verify(t, saved, nil)
		})
	}
}
