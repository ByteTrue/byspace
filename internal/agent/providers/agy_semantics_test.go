package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func agySemanticsConfig(t *testing.T, scenario string) (map[string]any, string) {
	t.Helper()
	script, err := filepath.Abs("testdata/agy-semantics.cjs")
	if err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "capture.jsonl")
	return map[string]any{"extends": "acp", "command": []any{"node", script, scenario, "acp"}, "env": map[string]any{"AGY_TEST_CAPTURE": capture, "SSH_CONNECTION": "fixture"}}, capture
}

func agyCapture(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var messages []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var message map[string]any
		if json.Unmarshal([]byte(line), &message) == nil {
			messages = append(messages, message)
		}
	}
	return messages
}

func TestSavedAntigravityPresetRetainsNamedACPMetadata(t *testing.T) {
	// This is the saved preset shape from buildAcpProviderConfigPatch, not a bare provider ID.
	config := map[string]any{
		"extends": "acp", "label": "Antigravity", "description": "Google Antigravity CLI (agy acp)",
		"command": []any{"agy", "acp"}, "env": map[string]any{},
	}
	spec, argv, err := ProviderSpecForLaunch("agy", config)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Protocol != "acp" || spec.DefaultModeID != "default" {
		t.Fatalf("saved preset lost its ACP runtime metadata: %+v", spec)
	}
	if !reflect.DeepEqual(argv, []string{"agy", "acp"}) || !reflect.DeepEqual(spec.DefaultArgs, []string{"acp"}) {
		t.Fatalf("saved preset command changed: argv=%v args=%v", argv, spec.DefaultArgs)
	}
	wantModes := []ModeDefinition{
		{ID: "default", Label: "Default", PermissionTier: "safe", Icon: "Shield", ColorTier: "safe"},
		{ID: "full-access", Label: "Full access", Description: "Approve tool requests without asking.", PermissionTier: "dangerous", Icon: "ShieldOff", ColorTier: "dangerous", IsUnattended: true},
	}
	if !reflect.DeepEqual(spec.Modes, wantModes) || len(spec.Models) != 0 {
		t.Fatalf("saved preset lost Antigravity controls: modes=%+v models=%+v", spec.Modes, spec.Models)
	}
}

func TestAgyDiagnosticAndVersionCache(t *testing.T) {
	config, capture := agySemanticsConfig(t, "ok")
	for i := 0; i < 2; i++ {
		diagnostic := BuildProviderDiagnostic(t.Context(), "antigravity", "", config)
		for _, want := range []string{"Version: 1.5.25", "SSH session: yes (SSH_CONNECTION)", "Sign-in: can differ from agy outside SSH"} {
			if !strings.Contains(diagnostic, want) {
				t.Fatalf("missing %q in %s", want, diagnostic)
			}
		}
	}
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "--version") != 1 {
		t.Fatalf("version probe not cached: %s", data)
	}
}

func TestAgyCommandsAndAppendedInstructions(t *testing.T) {
	for _, scenario := range []string{"ok", "no-append"} {
		t.Run(scenario, func(t *testing.T) {
			config, capture := agySemanticsConfig(t, scenario)
			session, err := StartProviderSession(LaunchConfig{Provider: "antigravity", ProviderConfig: config, Env: acpCatalogEnvironment(config), Cwd: t.TempDir(), SystemPrompt: "Only fixture instructions", SessionHandle: "agy-fixture"})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			commands, err := session.GetCommands(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(commands) != 2 || commands[0].Kind != "command" || commands[1].Kind != "skill" || commands[1].ArgumentHint != "<path>" {
				t.Fatalf("commands = %+v", commands)
			}
			for _, message := range agyCapture(t, capture) {
				if message["method"] == "session/load" {
					params := message["params"].(map[string]any)
					var want any
					if scenario == "ok" {
						want = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": "Only fixture instructions"}}}
					}
					if !reflect.DeepEqual(params["_meta"], want) {
						t.Fatalf("metadata = %#v; want %#v", params["_meta"], want)
					}
					if params["sessionId"] != "agy-fixture" {
						t.Fatalf("lost session metadata: %+v", params)
					}
					return
				}
			}
			t.Fatal("no session/load")
		})
	}
}

func TestAgyModesExposeIndependentPermissionTiers(t *testing.T) {
	config, _ := agySemanticsConfig(t, "ok")
	catalog, err := FetchACPProviderCatalog(t.Context(), "antigravity", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(catalog.Modes)
	if err != nil {
		t.Fatal(err)
	}
	var modes []map[string]any
	if err := json.Unmarshal(encoded, &modes); err != nil {
		t.Fatal(err)
	}
	expected := map[string][3]string{"default": {"safe", "Shield", "safe"}, "plan": {"safe", "ShieldEllipsis", "safe"}, "accept-edits": {"moderate", "ShieldPlus", "moderate"}, "auto": {"dangerous", "ShieldAlert", ""}, "future": {"dangerous", "ShieldAlert", ""}, "full-access": {"dangerous", "ShieldOff", "dangerous"}}
	if len(modes) != len(expected) {
		t.Fatalf("modes = %s", encoded)
	}
	for _, mode := range modes {
		want, ok := expected[mode["id"].(string)]
		if !ok {
			t.Fatalf("unexpected mode: %+v", mode)
		}
		if mode["permissionTier"] != want[0] || mode["icon"] != want[1] {
			t.Fatalf("mode = %+v, want %+v", mode, want)
		}
		color, _ := mode["colorTier"].(string)
		if color != want[2] {
			t.Fatalf("mode color: %+v", mode)
		}
		unattended, _ := mode["isUnattended"].(bool)
		if unattended != (mode["id"] == "full-access") {
			t.Fatalf("mode unattended: %+v", mode)
		}
	}
}

func TestAgyModesRequireExplicitElevation(t *testing.T) {
	for _, selected := range []string{"", "full-access", "accept-edits", "auto"} {
		t.Run("mode="+selected, func(t *testing.T) {
			config, capture := agySemanticsConfig(t, "elevated-default")
			session, err := StartProviderSession(LaunchConfig{Provider: "agy", ProviderConfig: config, Env: acpCatalogEnvironment(config), Cwd: t.TempDir(), ModeID: selected})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			want := selected
			if want == "" || want == "full-access" {
				want = "default"
			}
			var native any
			for _, msg := range agyCapture(t, capture) {
				if msg["method"] == "session/set_config_option" {
					native = msg["params"].(map[string]any)["value"]
				}
			}
			if native != want {
				t.Fatalf("native mode = %v; want %s", native, want)
			}
			modes := session.(interface {
				SetMode(context.Context, string) error
			})
			if err := modes.SetMode(t.Context(), "future"); err == nil || !strings.Contains(err.Error(), "native mode rejected") {
				t.Fatalf("native error = %v", err)
			}
			if err := modes.SetMode(t.Context(), "default"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAgyPermissionElevationIsExplicitAndReversible(t *testing.T) {
	config, _ := agySemanticsConfig(t, "ok")
	session, err := StartProviderSession(LaunchConfig{Provider: "antigravity", ProviderConfig: config, Env: acpCatalogEnvironment(config), Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var asked atomic.Int32
	var reportedMode atomic.Value
	stop := session.OnEvent(func(event map[string]any) {
		if event["type"] == "mode_changed" {
			reportedMode.Store(event["currentModeId"].(string))
		}
		if event["type"] != "permission_requested" {
			return
		}
		asked.Add(1)
		request := event["request"].(map[string]any)
		if err := session.RespondToPermission(request["id"].(string), map[string]any{"behavior": "allow"}); err != nil {
			t.Error(err)
		}
	})
	defer stop()
	modes := session.(interface {
		SetMode(context.Context, string) error
	})
	for _, step := range []struct {
		mode string
		asks int32
	}{{"default", 1}, {"full-access", 1}, {"default", 2}} {
		if err := modes.SetMode(t.Context(), step.mode); err != nil {
			t.Fatal(err)
		}
		if err := session.Prompt(t.Context(), "approval", nil); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		err := session.WaitForFinish(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		if reportedMode.Load() != step.mode {
			t.Fatalf("native update reported mode %v; want %s", reportedMode.Load(), step.mode)
		}
		if asked.Load() != step.asks {
			t.Fatalf("mode %s asked %d times; want %d", step.mode, asked.Load(), step.asks)
		}
	}
}

func TestAgyNativeExecutorErrors(t *testing.T) {
	config, _ := agySemanticsConfig(t, "ok")
	session, err := StartProviderSession(LaunchConfig{Provider: "agy", ProviderConfig: config, Env: acpCatalogEnvironment(config), Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, tc := range []struct {
		text  string
		fails bool
	}{{"Hello", false}, {"\n⚠ agent executor error: model not exist\n", true}, {"failed to construct executor: plan model not specified", true}, {"Quoted agent executor error: not a native failure", false}} {
		if err := session.Prompt(t.Context(), tc.text, nil); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		err := session.WaitForFinish(ctx)
		cancel()
		if (err != nil) != tc.fails {
			t.Fatalf("text %q: error=%v", tc.text, err)
		}
		if tc.fails && !strings.Contains(tc.text, err.Error()) {
			t.Fatalf("native message lost: %v", err)
		}
	}
}

func TestAgyOptInDefinition(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		for _, builtin := range BuiltinProviders() {
			if builtin.ID == provider {
				t.Fatal("Antigravity was enabled by default")
			}
		}
		spec := GetProviderSpec(provider)
		if spec.Features == nil {
			t.Fatal("opt-in features must encode as an empty array, not null")
		}
		if spec.Binary != "agy" || !reflect.DeepEqual(spec.DefaultArgs, []string{"acp"}) || spec.DefaultModeID != "default" {
			t.Fatalf("opt-in launch = %+v", spec)
		}
	}
}

func TestAgyFailedVersionProbesAreRetried(t *testing.T) {
	for _, scenario := range []string{"version-empty", "version-fail"} {
		t.Run(scenario, func(t *testing.T) {
			config, capture := agySemanticsConfig(t, scenario)
			for i := 0; i < 2; i++ {
				if diagnostic := BuildProviderDiagnostic(t.Context(), "agy", "", config); !strings.Contains(diagnostic, "did not report its version") {
					t.Fatalf("diagnostic=%s", diagnostic)
				}
			}
			data, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(string(data), "--version") != 2 {
				t.Fatalf("failed probe cached: %s", data)
			}
		})
	}
}

func TestAgyVersionCacheInvalidatesChangedWrapper(t *testing.T) {
	config, capture := agySemanticsConfig(t, "ok")
	command := config["command"].([]any)
	source, err := os.ReadFile(command[1].(string))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "agy-wrapper.cjs")
	if err := os.WriteFile(script, source, 0600); err != nil {
		t.Fatal(err)
	}
	command[1] = script
	for i := 0; i < 2; i++ {
		diagnostic := BuildProviderDiagnostic(t.Context(), "agy", "", config)
		if !strings.Contains(diagnostic, "Version: 1.5.25") {
			t.Fatalf("diagnostic = %s", diagnostic)
		}
		source = append(source, []byte("\n// Changed installation\n")...)
		if err := os.WriteFile(script, source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "--version") != 2 {
		t.Fatalf("changed wrapper was cached: %s", data)
	}
}

func TestAgyRejectsUnconfirmedSafeMode(t *testing.T) {
	config, _ := agySemanticsConfig(t, "unacknowledged-mode")
	session, err := StartProviderSession(LaunchConfig{Provider: "agy", ProviderConfig: config, Env: acpCatalogEnvironment(config), Cwd: t.TempDir()})
	if err == nil {
		session.Close()
		t.Fatal("started with an unconfirmed safe mode while native mode remained auto")
	}
	if !strings.Contains(err.Error(), "did not confirm mode selection") {
		t.Fatalf("mode error = %v", err)
	}
}

func TestAgyRejectsOldVersionBeforeACP(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			config, capture := agySemanticsConfig(t, "old")
			session, err := StartProviderSession(LaunchConfig{Provider: provider, ProviderConfig: config, Env: acpCatalogEnvironment(config), Cwd: t.TempDir()})
			if err == nil {
				session.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "1.5.0 is older than 1.5.1") || !strings.Contains(err.Error(), "SSH session: yes (SSH_CONNECTION)") {
				t.Fatalf("version error = %v", err)
			}
			if messages := agyCapture(t, capture); len(messages) != 0 {
				t.Fatalf("ACP started before version rejection: %+v", messages)
			}
		})
	}
}
