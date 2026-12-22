package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestCompoundModelIdentityPeer(t *testing.T) {
	protocol := os.Getenv("BYSPACE_COMPOUND_IDENTITY_PEER")
	if protocol == "" {
		return
	}
	provider, model := "fixture", "launch/model"
	for i, arg := range os.Args {
		if arg == "--model" && i+1 < len(os.Args) {
			provider, model, _ = strings.Cut(os.Args[i+1], "/")
		}
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	capture, err := os.OpenFile(os.Getenv("BYSPACE_COMPOUND_CAPTURE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		os.Exit(1)
	}
	defer capture.Close()
	wire := json.NewEncoder(capture)
	for {
		var req map[string]any
		if in.Decode(&req) != nil {
			os.Exit(0)
		}
		_ = wire.Encode(req)
		result := map[string]any{}
		method, _ := req["method"].(string)
		params, _ := req["params"].(map[string]any)
		switch method {
		case "initialize":
			result["schema"] = map[string]any{"fingerprint": "fixture"}
		case "model/list":
			result["data"] = []any{map[string]any{"id": "fixture/model", "displayName": "Fixture model", "isDefault": true}}
		case "thread/start", "thread/resume":
			provider, _ = params["modelProvider"].(string)
			model, _ = params["model"].(string)
			result["thread"] = map[string]any{"id": "identity-thread"}
		case "thread/read":
			result["thread"] = map[string]any{"id": "identity-thread", "turns": []any{}}
		case "turn/start":
			result["turn"] = map[string]any{"id": "identity-turn"}
		case "session/start", "session/resume":
			if value, ok := params["modelId"].(string); ok {
				model = value
			}
			result = map[string]any{"session": map[string]any{"sessionId": "identity-session", "providerId": provider, "modelId": model}, "viewCursor": "identity-cursor", "history": map[string]any{"mode": "inline", "items": []any{}}}
		case "session/setModel":
			selected := params["model"].(map[string]any)
			provider, _ = selected["providerId"].(string)
			model, _ = selected["modelId"].(string)
		}
		if protocol == "pi" {
			switch req["type"] {
			case "set_model":
				provider, _ = req["provider"].(string)
				model, _ = req["modelId"].(string)
				result = map[string]any{"provider": provider, "id": model}
			case "get_state":
				result = map[string]any{"sessionId": "identity-session", "model": map[string]any{"provider": provider, "id": model}}
			}
			_ = out.Encode(map[string]any{"id": req["id"], "type": "response", "command": req["type"], "success": true, "data": result})
		} else {
			if method == "turn/start" {
				_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"threadId": params["threadId"], "turn": map[string]any{"id": "identity-turn"}}})
			}
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
			if method == "turn/start" {
				_ = out.Encode(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": params["threadId"], "turn": map[string]any{"id": "identity-turn", "status": "completed"}}})
			}
		}
	}
}

func TestCompoundModelIdentityControlAndResume(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ provider, launch, selected, nativeProvider, nativeModel string }{
		{"codex", "openai/launch/model", "magpie/vendor/nested/model", "magpie", "vendor/nested/model"},
		{"codex", "magpie/launch/model", "openai/nested/model", "openai", "nested/model"},
		{"codex", "launch/model", "vendor/nested/model", "", "vendor/nested/model"},
		{"pi", "fixture/launch/model", "fixture/nested/model", "fixture", "nested/model"},
		{"muse", "fixture/launch/model", "fixture/nested/model", "fixture", "nested/model"},
	} {
		t.Run(tc.provider+"/"+tc.selected, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			srv := newIsolatedTestServer(t, t.TempDir())
			if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
				"codex": map[string]any{"enabled": true},
				"pi":    map[string]any{"enabled": true},
				"muse":  map[string]any{"enabled": true},
			}}); err != nil {
				t.Fatal(err)
			}
			model := tc.launch
			rec := coldAgent(t, srv, "agt_compound_identity", tc.provider)
			rec.Config = &store.AgentConfig{Model: &model}
			rec.Persistence = &store.AgentPersistenceHandle{SessionID: "identity-session", NativeHandle: "identity-session"}
			if err := srv.store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			wirePath := filepath.Join(srv.homeDir, "compound.jsonl")
			var launched providers.LaunchConfig
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				launched = cfg
				cfg.CommandOverride = ""
				cfg.Env = append(os.Environ(), "BYSPACE_COMPOUND_IDENTITY_PEER="+tc.provider, "BYSPACE_COMPOUND_CAPTURE="+wirePath)
				cfg.MCPServers = nil
				cfg.ProviderConfig = map[string]any{"command": []any{binary, "-test.run=^TestCompoundModelIdentityPeer$", "--"}}
				return providers.StartProviderSession(cfg)
			}
			mp, err := srv.startOrGetPiAgent(rec)
			if err != nil {
				t.Fatal(err)
			}
			for _, bundle := range []bool{false, true} {
				sink := &recordingSink{}
				if bundle {
					srv.handleAgentConfigApply(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "config": map[string]any{"modelId": tc.selected}}))
				} else {
					srv.handleSetAgentModel(t.Context(), sink, request(t, map[string]any{"agentId": rec.ID, "modelId": tc.selected}))
				}
				if responsePayload(t, sink)["accepted"] != true {
					t.Fatal(responsePayload(t, sink))
				}
				saved, err := store.New(srv.homeDir).GetAgent(rec.ID)
				if err != nil || saved.Config.Model == nil || *saved.Config.Model != tc.selected {
					t.Fatalf("saved model=%v want=%q err=%v", saved.Config.Model, tc.selected, err)
				}
				mp, err = srv.restartAgentSession(t.Context(), mp)
				if err != nil {
					t.Fatal(err)
				}
				if launched.Model != tc.nativeModel || launched.ModelProvider != tc.nativeProvider {
					t.Fatalf("resume launch=%s/%s want=%s/%s", launched.ModelProvider, launched.Model, tc.nativeProvider, tc.nativeModel)
				}
				if tc.provider == "codex" {
					if err := mp.session.Prompt(ctx, "fixture-only identity check", nil); err != nil {
						t.Fatal(err)
					}
					if err := mp.session.WaitForFinish(ctx); err != nil {
						t.Fatal(err)
					}
					assertCodexIdentityWire(t, wirePath, tc.nativeModel)
					continue
				}
				state, err := mp.session.GetState(t.Context())
				if err != nil || state.Model == nil || state.Model.ID != tc.nativeModel || state.Model.Provider != tc.nativeProvider {
					t.Fatalf("resumed model=%+v want=%s/%s err=%v", state.Model, tc.nativeProvider, tc.nativeModel, err)
				}
			}
		})
	}
}

func assertCodexIdentityWire(t *testing.T, path, want string) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	var lastModel string
	for decoder.More() {
		var req struct {
			Method string `json:"method"`
			Params struct {
				Model string `json:"model"`
			} `json:"params"`
		}
		if err := decoder.Decode(&req); err != nil {
			t.Fatal(err)
		}
		if req.Method == "turn/start" {
			lastModel = req.Params.Model
		}
	}
	if lastModel != want {
		t.Fatalf("native Codex turn model=%q want=%q", lastModel, want)
	}
}
