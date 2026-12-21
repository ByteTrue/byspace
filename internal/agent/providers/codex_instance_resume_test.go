package providers_test

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
)

func TestCodexDerivedIdentityResumeAndRewind(t *testing.T) {
	for _, saved := range append(make([]string, 0), "byspace:work-codex", "work-codex") {
		t.Run(saved, func(t *testing.T) {
			peer := codexfixture.New(t, saved, nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			cfg := providers.LaunchConfig{Provider: "work-codex", ProviderConfig: peer.Config("work-codex"), Cwd: peer.Home, SessionHandle: "saved-thread", Model: "org/model", ModeID: "auto", ProviderOptions: map[string]any{"sandbox_mode": "read-only", "approval_policy": "on-request"}, Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)}
			session, err := providers.StartProviderSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			native := session.(*providers.CodexSession)
			if err := native.LoadNativeHistory(context.Background()); err != nil {
				t.Fatal(err)
			}
			rows := session.Timeline()
			if len(rows) != 1 || rows[0].Item.Type != "user_message" {
				t.Fatalf("native history = %#v", rows)
			}
			if _, err := session.SetModel(context.Background(), "openai", "org/next"); err != nil {
				t.Fatal(err)
			}
			if err := native.RewindConversation(context.Background(), rows[0].Item.MessageID); err != nil {
				t.Fatal(err)
			}
			found := make(map[string]bool)
			for _, req := range peer.Requests(t) {
				method := req["method"].(string)
				if method != "thread/resume" && method != "thread/fork" {
					continue
				}
				found[method] = true
				params := req["params"].(map[string]any)
				inner := params["config"].(map[string]any)
				if params["modelProvider"] != saved || inner["model_provider"] != saved || inner["sandbox_mode"] != "read-only" || inner["approval_policy"] != "on-request" {
					t.Fatalf("lost saved identity/options on %s: %#v", method, params)
				}
				if method == "thread/fork" && (params["model"] != "org/next" || params["beforeTurnId"] != "turn-1" || params["sandbox"] != "read-only") {
					t.Fatalf("wrong fork selection: %#v", params)
				}
			}
			if !reflect.DeepEqual(found, map[string]bool{"thread/resume": true, "thread/fork": true}) {
				t.Fatalf("missing operations: %#v", found)
			}
		})
	}
}

func TestCodexDerivedIdentityRejectsForeignHistory(t *testing.T) {
	peer := codexfixture.New(t, "byspace:work-codex", nil)
	peer.RespondWithProviderSequence(t, "thread/read", append(make([]string, 0), "byspace:work-codex", "byspace:other"))
	cfg := providers.LaunchConfig{Provider: "work-codex", CommandOverride: peer.Command[0], ProviderConfig: peer.Config("work-codex"), Cwd: peer.Home, SessionHandle: "saved-thread", Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)}
	session, err := providers.StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.(*providers.CodexSession).LoadNativeHistory(context.Background()); err == nil {
		t.Fatal("loaded a foreign provider's history after resume")
	}
	if len(session.Timeline()) != 0 {
		t.Fatal("foreign history reached the timeline")
	}
}

func TestCodexDerivedIdentityRejectsUnownedResume(t *testing.T) {
	for _, saved := range append(make([]string, 0), "openai", "byspace:other", "other", "", "byspace:work-codex-extra") {
		t.Run(saved, func(t *testing.T) {
			peer := codexfixture.New(t, saved, nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			_, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "work-codex", ProviderConfig: peer.Config("work-codex"), Cwd: peer.Home, SessionHandle: "foreign-thread", Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)})
			if err == nil || !strings.Contains(err.Error(), "different provider instance") {
				t.Fatalf("unowned resume error = %v", err)
			}
			for _, req := range peer.Requests(t) {
				if req["method"] == "thread/resume" || req["method"] == "thread/start" {
					t.Fatalf("modified foreign thread: %#v", req)
				}
			}
		})
	}
}

func TestCodexDerivedIdentityBuiltinNamespaceCollisions(t *testing.T) {
	for _, id := range append(make([]string, 0), "openai", "ollama", "lmstudio", "amazon-bedrock", "amazon-bedrock-runtime", "gcp") {
		t.Run(id, func(t *testing.T) {
			peer := codexfixture.New(t, "", []map[string]any{{"id": "owned", "modelProvider": "byspace:" + id}, {"id": "native", "modelProvider": id}})
			t.Setenv(strings.ToUpper(strings.ReplaceAll(id, "-", "_"))+"_COMMAND", peer.Command[0])
			cfg := providers.LaunchConfig{Provider: id, ProviderConfig: peer.Config(id), Cwd: peer.Home, Env: append(make([]string, 0), "CODEX_HOME="+peer.Home)}
			session, err := providers.StartProviderSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			rows, err := providers.ListCodexSessions(context.Background(), cfg, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 1 || rows[0].ProviderHandleID != "owned" {
				t.Fatalf("claimed built-in thread: %#v", rows)
			}
			for _, req := range peer.Requests(t) {
				if req["method"] != "thread/start" {
					continue
				}
				inner := req["params"].(map[string]any)["config"].(map[string]any)
				definitions := inner["model_providers"].(map[string]any)
				if len(definitions) != 1 || definitions["byspace:"+id] == nil {
					t.Fatalf("overrode Codex namespace: %#v", definitions)
				}
			}
		})
	}
}

func TestCodexDerivedIdentityUsesOnlyExplicitEndpoint(t *testing.T) {
	peer := codexfixture.New(t, "", nil)
	t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
	cfg := peer.Config("work-codex")
	delete(cfg, "env")
	session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "work-codex", ProviderConfig: cfg, Cwd: peer.Home, Env: append(make([]string, 0), "OPENAI_BASE_URL=https://ambient.invalid", "CODEX_HOME="+peer.Home)})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, req := range peer.Requests(t) {
		if req["method"] != "thread/start" {
			continue
		}
		params := req["params"].(map[string]any)
		if params["modelProvider"] != nil || params["config"] != nil {
			t.Fatalf("ambient endpoint changed native identity: %#v", params)
		}
	}
}

func TestCodexDerivedIdentityBuiltinRemainsNative(t *testing.T) {
	peer := codexfixture.New(t, "", nil)
	t.Setenv("CODEX_COMMAND", peer.Command[0])
	session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "codex", ProviderConfig: peer.Config("codex"), Cwd: peer.Home})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, req := range peer.Requests(t) {
		if req["method"] != "thread/start" {
			continue
		}
		params := req["params"].(map[string]any)
		if params["modelProvider"] != nil || params["config"] != nil {
			t.Fatalf("built-in became a derived endpoint: %#v", params)
		}
	}
}

func TestCodexDerivedIdentityRejectsNamespaceAlias(t *testing.T) {
	peer := codexfixture.New(t, "", nil)
	config := peer.Config("byspace:work-codex")
	session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "byspace:work-codex", CommandOverride: peer.Command[0], ProviderConfig: config, Cwd: peer.Home})
	if err == nil {
		_ = session.Close()
		t.Fatal("accepted an instance ID that aliases another instance's namespace")
	}
	if _, err := os.Stat(peer.Capture); !os.IsNotExist(err) {
		t.Fatalf("invalid instance ID launched peer: %v", err)
	}
}

func TestCodexDerivedIdentityRejectsResolvedMismatch(t *testing.T) {
	for _, method := range append(make([]string, 0), "thread/start", "thread/resume") {
		t.Run(method, func(t *testing.T) {
			peer := codexfixture.New(t, "byspace:work-codex", nil)
			peer.RespondWithProvider(t, method, "byspace:other")
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			cfg := providers.LaunchConfig{Provider: "work-codex", ProviderConfig: peer.Config("work-codex"), Cwd: peer.Home}
			if method == "thread/resume" {
				cfg.SessionHandle = "saved-thread"
			}
			session, err := providers.StartProviderSession(cfg)
			if err == nil {
				_ = session.Close()
				t.Fatal("accepted a resolved native identity mismatch")
			}
			if !strings.Contains(err.Error(), "different provider instance") {
				t.Fatalf("mismatch error = %v", err)
			}
		})
	}
}

func TestCodexDerivedIdentityRejectsInvalidEndpointBeforeLaunch(t *testing.T) {
	for _, endpoint := range append(make([]string, 0), "https://userinfo@gateway.invalid", "https://gateway.invalid?token=private", "https://gateway.invalid#private", "file:///private") {
		t.Run(endpoint, func(t *testing.T) {
			peer := codexfixture.New(t, "", nil)
			t.Setenv("WORK_CODEX_COMMAND", peer.Command[0])
			cfg := peer.Config("work-codex")
			cfg["env"].(map[string]any)["OPENAI_BASE_URL"] = endpoint
			_, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "work-codex", ProviderConfig: cfg, Cwd: peer.Home})
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("endpoint validation leaked input or succeeded: %v", err)
			}
			if _, err := os.Stat(peer.Capture); !os.IsNotExist(err) {
				t.Fatalf("invalid endpoint launched peer: %v", err)
			}
		})
	}
}
