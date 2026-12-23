package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProviderEnvironmentACPPeer(t *testing.T) {
	peer := os.Getenv("BYSPACE_290_ACP_PEER")
	if peer == "" {
		return
	}
	for _, key := range []string{"CLAUDECODE", "BYSPACE_NODE_ENV", "PI_SESSION_ID"} {
		if _, present := os.LookupEnv(key); present {
			os.Exit(23)
		}
	}
	if os.Getenv("BYSPACE_AGENT_ID") != "fixture-agent" || os.Getenv("BYSPACE_AGENT_CREDENTIAL") != "fixture-credential" || os.Getenv("NO_PROXY") != "service.invalid,127.0.0.1,localhost,::1" {
		os.Exit(24)
	}
	if expected := os.Getenv("BYSPACE_290_EXPECT_ORDER"); expected != "" && os.Getenv("ORDER") != expected {
		os.Exit(27)
	}
	for _, tool := range strings.Fields(os.Getenv("BYSPACE_290_EXPECT_TOOLS")) {
		if !slices.Contains(os.Args, tool) {
			os.Exit(28)
		}
	}
	if peer == "claude" {
		runProviderEnvironmentClaudePeer()
		os.Exit(0)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(25)
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}
		case "session/new":
			result = map[string]any{"sessionId": "fixture-session"}
		default:
			continue
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}) != nil {
			os.Exit(26)
		}
	}
	os.Exit(0)
}

func runProviderEnvironmentClaudePeer() {
	encoder := json.NewEncoder(os.Stdout)
	_ = encoder.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "fixture-session"})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || request.Type != "user" {
			continue
		}
		_ = encoder.Encode(map[string]any{"type": "assistant", "message": map[string]any{
			"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "fixture-response"}},
		}})
		_ = encoder.Encode(map[string]any{"type": "result", "session_id": "fixture-session", "result": "fixture-response"})
	}
}

func TestProviderEnvironmentDerivedLauncherReachesProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	configs := EffectiveProviderConfigs(map[string]any{
		"claude": map[string]any{
			"command":         []any{exe, "-test.run=^TestProviderEnvironmentACPPeer$", "--"},
			"env":             map[string]any{"BYSPACE_290_ACP_PEER": "claude", "ORDER": "base", "BYSPACE_290_EXPECT_ORDER": "base", "BYSPACE_290_EXPECT_TOOLS": "WebSearch"},
			"disallowedTools": []any{"WebSearch"},
		},
		"fixture-derived": map[string]any{
			"extends": "claude", "label": "Derived",
			"env":             map[string]any{"ORDER": "derived", "BYSPACE_290_EXPECT_ORDER": "derived", "BYSPACE_290_EXPECT_TOOLS": "WebSearch WebFetch"},
			"disallowedTools": []any{"WebFetch"},
		},
	})
	for _, id := range []string{"claude", "fixture-derived"} {
		t.Run(id, func(t *testing.T) {
			dir := t.TempDir()
			config := configs[id].(map[string]any)
			env := ProviderEnvironment([]string{"HOME=" + dir, "USERPROFILE=" + dir, "NO_PROXY=service.invalid"}, config)
			env = append(env, "BYSPACE_AGENT_ID=fixture-agent", "BYSPACE_AGENT_CREDENTIAL=fixture-credential")
			session, err := StartProviderSession(LaunchConfig{Provider: id, ProviderConfig: config, Cwd: dir, Env: env})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := session.Prompt(ctx, "fixture prompt", nil); err != nil {
				t.Fatal(err)
			}
			if err := session.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			state, err := session.GetState(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if state.SessionID != "fixture-session" {
				t.Fatalf("session = %q, want fixture-session", state.SessionID)
			}
		})
	}
}

func TestProviderEnvironmentReachesACPProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	session, err := StartACPSession(LaunchConfig{
		Provider: "fixture", Cwd: dir,
		Env: []string{
			"BYSPACE_290_ACP_PEER=fixture", "HOME=" + dir, "USERPROFILE=" + dir,
			"BYSPACE_AGENT_ID=fixture-agent", "BYSPACE_AGENT_CREDENTIAL=fixture-credential",
			"CLAUDECODE=fixture-parent", "BYSPACE_NODE_ENV=fixture-runtime", "PI_SESSION_ID=fixture-parent",
			"NO_PROXY=service.invalid", "HTTP_PROXY=http://127.0.0.1:12345",
		},
	}, ProviderSpec{ID: "fixture", Binary: exe, DefaultArgs: []string{"-test.run=^TestProviderEnvironmentACPPeer$"}}, exe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	state, err := session.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.SessionID != "fixture-session" {
		t.Fatalf("session = %q, want fixture-session", state.SessionID)
	}
}

func TestResolvedOpenCodeEnvironmentDoesNotShareInheritedPool(t *testing.T) {
	inherited := openCodePoolKey("fixture-home", "fixture-command", nil, nil)
	resolved := openCodePoolKey("fixture-home", "fixture-command", nil, map[string]string{})
	if inherited == resolved {
		t.Fatal("an explicit empty environment must not reuse a host-inheriting pool")
	}
}

func TestResolvedOpenCodeEnvironmentDoesNotReinherit(t *testing.T) {
	env := openCodeLaunchEnvironment(map[string]string{"HTTP_PROXY": "http://127.0.0.1:12345", "NO_PROXY": "service.invalid"})
	want := []string{"HTTP_PROXY=http://127.0.0.1:12345", "NO_PROXY=service.invalid,127.0.0.1,localhost,::1"}
	if !slices.Equal(env, want) {
		t.Fatalf("resolved environment = %v, want only the supplied environment %v", env, want)
	}
}

func TestResolvedOpenCodeEnvironmentHasNoAgentIdentity(t *testing.T) {
	resolved := ProviderEnvironment([]string{"HTTP_PROXY=http://127.0.0.1:12345"}, nil)
	resolved = append(resolved, "BYSPACE_AGENT_ID=fixture-agent", "BYSPACE_AGENT_CREDENTIAL=fixture-credential", "BYSPACE_HOME=fixture-home")
	pooled := openCodePoolEnv(resolved)
	want := map[string]string{
		"HTTP_PROXY": "http://127.0.0.1:12345", "NO_PROXY": "127.0.0.1,localhost,::1", "BYSPACE_HOME": "fixture-home",
	}
	if path := expectedOpenCodePoolPathWithoutHome(); path != "" {
		want["PATH"] = path
	}
	if !reflect.DeepEqual(pooled, want) {
		t.Fatalf("pooled environment = %v, want %v", pooled, want)
	}
}

func TestProviderEnvironmentOnlyDaemonCanAssignIdentity(t *testing.T) {
	env := ProviderEnvironment([]string{
		"BYSPACE_AGENT_ID=parent-agent", "BYSPACE_AGENT_CREDENTIAL=parent-fixture",
		"PI_SESSION_ID=parent-session", "CLAUDECODE=parent-session", "BYSPACE_NODE_ENV=parent-runtime",
	}, map[string]any{"env": map[string]any{
		"BYSPACE_AGENT_ID": "provider-agent", "BYSPACE_AGENT_CREDENTIAL": "provider-fixture", "CLAUDECODE": "provider-session",
	}}, map[string]string{
		"BYSPACE_AGENT_ID": "session-agent", "BYSPACE_AGENT_CREDENTIAL": "session-fixture", "BYSPACE_NODE_ENV": "session-runtime",
		"CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING": "true",
	})
	want := []string{"CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true", "NO_PROXY=127.0.0.1,localhost,::1"}
	if !slices.Equal(env, want) {
		t.Fatalf("untrusted identity or runtime state reached launch: %v", env)
	}
}

func TestProviderEnvironmentUnsetThenOverlayPrecedence(t *testing.T) {
	base := []string{"PATH=/fixture/bin", "REMOVE=ambient", "RESTORE=ambient", "ORDER=ambient", "EMPTY=ambient"}
	config := map[string]any{
		"unsetEnv": []any{"REMOVE", "RESTORE"},
		"env":      map[string]any{"RESTORE": "provider", "ORDER": "provider", "EMPTY": ""},
	}
	env := ProviderEnvironment(base, config, map[string]string{"ORDER": "session"})
	want := []string{"PATH=/fixture/bin", "RESTORE=provider", "ORDER=session", "EMPTY=", "NO_PROXY=127.0.0.1,localhost,::1"}
	if len(env) != len(want) {
		t.Fatalf("environment = %v, want %v", env, want)
	}
	for _, entry := range want {
		if !slices.Contains(env, entry) {
			t.Errorf("missing %q in %v", entry, env)
		}
	}
	if !reflect.DeepEqual(base, []string{"PATH=/fixture/bin", "REMOVE=ambient", "RESTORE=ambient", "ORDER=ambient", "EMPTY=ambient"}) {
		t.Fatalf("base environment was mutated: %v", base)
	}
}
