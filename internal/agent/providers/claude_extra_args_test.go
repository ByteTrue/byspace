package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClaudeExtraArgsLegitimateFlagsAndHostAuthority(t *testing.T) {
	cfg := LaunchConfig{
		Provider: "claude",
		Cwd:      t.TempDir(),
		ProviderOptions: map[string]any{
			"extraArgs": map[string]any{
				"chrome":               nil,
				"model":                "x",
				"replay-user-messages": nil,
				"max-turns":            "3",
			},
		},
	}
	options, err := EffectiveProviderOptions(cfg.Provider, cfg.ProviderConfig, cfg.ProviderOptions)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ProviderOptions = options
	args, err := buildClaudeLaunchArgs(cfg)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, "\x00")
	for _, want := range []string{"--chrome", "--model\x00x", "--replay-user-messages", "--max-turns\x003"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %v missing %q", args, want)
		}
	}
	// A host-selected model or effort owns the corresponding flag; user extraArgs cannot replace it.
	for _, host := range []LaunchConfig{
		{Provider: "claude", Model: "claude-opus-5-5", Cwd: cfg.Cwd, ProviderOptions: map[string]any{"extraArgs": map[string]any{"model": "x"}}},
		{Provider: "claude", ThinkingOptionID: "high", Cwd: cfg.Cwd, ProviderOptions: map[string]any{"extraArgs": map[string]any{"effort": "low"}}},
	} {
		if _, err := buildClaudeLaunchArgs(host); err == nil {
			t.Fatalf("host authority bypassed by extraArgs: %+v", host.ProviderOptions)
		}
	}
	for _, extraArgs := range []map[string]any{
		{"permission-mode": "bypassPermissions"},
		{"permission_mode": "bypassPermissions"},
		{"permission-mode=bypassPermissions": ""},
		{"dangerously-skip-permissions": nil},
		{"allow-dangerously-skip-permissions": nil},
		{"permission-prompt-tool": "none"},
		{"system-prompt": "replacement"},
		{"append-system-prompt": "replacement"},
		{"resume": "other-session"},
		{"session-id": "other-session"},
		{"input-format": "text"},
		{"output-format": "json"},
		{"mcp-config": `{"mcpServers":{}}`},
		{"strict-mcp-config": nil},
		{"setting-sources": "user"},
		{"allowedTools": []any{"Bash"}},
		{"--chrome": nil},
	} {
		options := map[string]any{"extraArgs": extraArgs}
		if _, err := EffectiveProviderOptions("claude", map[string]any{"options": options}, nil); err == nil {
			t.Fatalf("accepted host-owned/invalid extraArgs %#v", extraArgs)
		}
		if _, err := buildClaudeLaunchArgs(LaunchConfig{Provider: "claude", Cwd: cfg.Cwd, ProviderOptions: options}); err == nil {
			t.Fatalf("adapter emitted host-owned/invalid extraArgs %#v", extraArgs)
		}
	}
}

func TestClaudeExtraArgsMergesSettingsFileAndInlineJSON(t *testing.T) {
	cwd := t.TempDir()
	settingsPath := filepath.Join(cwd, "user-settings.json")
	userSettings := `{"env":{"ENABLE_TOOL_SEARCH":"false"},"permissions":{"deny":["Monitor"]},"fastMode":true}`
	if err := os.WriteFile(settingsPath, []byte(userSettings), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name       string
		settings   string
		wantEnvKey string
	}{
		{"file", "user-settings.json", "ENABLE_TOOL_SEARCH"},
		{"inline", userSettings, "ENABLE_TOOL_SEARCH"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := effectiveLaunchConfig(LaunchConfig{
				Provider:        "claude",
				Model:           "claude-opus-5-5",
				Cwd:             cwd,
				FeatureValues:   map[string]any{"fast_mode": false},
				ProviderOptions: map[string]any{"extraArgs": map[string]any{"chrome": nil, "settings": tt.settings}},
			})
			if err != nil {
				t.Fatal(err)
			}
			args, err := buildClaudeLaunchArgs(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(args, "--chrome") {
				t.Fatalf("legitimate flag lost: %v", args)
			}
			var settings map[string]any
			settingsCount := 0
			for i, arg := range args {
				if arg == "--settings" {
					settingsCount++
					if i+1 >= len(args) {
						t.Fatal("missing settings payload")
					}
					if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
						t.Fatal(err)
					}
				}
			}
			if settingsCount != 1 {
				t.Fatalf("settings flags = %d, args %v", settingsCount, args)
			}
			env, _ := settings["env"].(map[string]any)
			permissions, _ := settings["permissions"].(map[string]any)
			if env["ENABLE_TOOL_SEARCH"] != "false" || permissions["deny"] == nil {
				t.Fatalf("extraArgs settings lost: %#v", settings)
			}
			// Host feature values still override an inherited CLI setting.
			if settings["fastMode"] != false {
				t.Fatalf("host fastMode override lost: %#v", settings)
			}
		})
	}
	if _, err := EffectiveProviderOptions("claude", map[string]any{"options": map[string]any{"extraArgs": map[string]any{"settings": map[string]any{"hooks": map[string]any{}}}}}, nil); err == nil {
		t.Fatal("non-string extraArgs settings accepted")
	}
	// A settings file cannot inject host-owned hook/MCP identity.
	badSettings := filepath.Join(cwd, "bad.json")
	if err := os.WriteFile(badSettings, []byte(`{"hooks":{"PreToolUse":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildClaudeLaunchArgs(LaunchConfig{
		Provider: "claude", Cwd: cwd,
		ProviderOptions: map[string]any{"extraArgs": map[string]any{"settings": badSettings}},
	}); err == nil {
		t.Fatal("extraArgs settings file overrode hooks")
	}
}

func TestClaudeExtraArgsPeer(t *testing.T) {
	if os.Getenv("BYSPACE_CLAUDE_EXTRA_ARGS_PEER") != "1" {
		return
	}
	args := os.Args[1:]
	if len(args) > 0 && args[len(args)-1] == "--version" {
		_, _ = os.Stdout.WriteString("2.1.284 (Claude Code)\n")
		os.Exit(0)
	}
	if data, err := json.Marshal(args); err == nil {
		_ = os.WriteFile(os.Getenv("BYSPACE_CLAUDE_EXTRA_ARGS_LOG"), data, 0o600)
	}
	os.Exit(0)
}

func TestClaudeExtraArgsHighestSeamArgv(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(exe) {
		t.Fatalf("test executable is not absolute: %s", exe)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.json")
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"ENABLE_TOOL_SEARCH":"false"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"command": []any{exe, "-test.run=^TestClaudeExtraArgsPeer$", "--"},
		"env": map[string]any{
			"BYSPACE_CLAUDE_EXTRA_ARGS_PEER": "1",
			"BYSPACE_CLAUDE_EXTRA_ARGS_LOG":  log,
			"CLAUDE_CONFIG_DIR":              dir,
		},
	}
	session, err := StartProviderSession(LaunchConfig{
		Provider:       "claude",
		ProviderConfig: config,
		Cwd:            dir,
		Model:          "claude-opus-5-5",
		ProviderOptions: map[string]any{
			"extraArgs": map[string]any{"chrome": nil, "settings": "settings.json"},
		},
		FeatureValues: map[string]any{"fast_mode": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = session.Close()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	if err := json.Unmarshal(data, &args); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, "\x00")
	if !strings.Contains(joined, "--chrome") || !strings.Contains(joined, "--model\x00claude-opus-5-5") {
		t.Fatalf("controlled argv = %v", args)
	}
	if strings.Count(joined, "--settings") != 1 || !strings.Contains(joined, `"ENABLE_TOOL_SEARCH":"false"`) || !strings.Contains(joined, `"fastMode":true`) {
		t.Fatalf("controlled argv settings = %v", args)
	}
	if strings.Contains(joined, "--dangerously-skip-permissions") {
		t.Fatalf("controlled argv elevated policy: %v", args)
	}
}
