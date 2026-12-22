package providers

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The mode picker, the thinking picker and the Fast toggle only reach Codex on turn/start. Each of
// these was silently dropped before: the record changed, the UI changed, and Codex kept its defaults.
func TestCodexTurnParamsCarryModeThinkingAndFast(t *testing.T) {
	params := codexTurnParams(codexTurnState{
		ThreadID:      "th_1",
		Cwd:           "/repo",
		Model:         "gpt-5.4",
		ModeID:        "full-access",
		Thinking:      "high",
		FeatureValues: map[string]any{"fast_mode": true},
		Input:         []map[string]any{{"type": "text", "text": "hi"}},
	})

	if params["approvalPolicy"] != "never" {
		t.Errorf("approvalPolicy = %v, want the full-access preset", params["approvalPolicy"])
	}
	sandbox, _ := params["sandboxPolicy"].(map[string]any)
	if sandbox["type"] != "dangerFullAccess" {
		t.Errorf("sandboxPolicy = %v", sandbox)
	}
	if params["effort"] != "high" {
		t.Errorf("effort = %v, want the thinking level", params["effort"])
	}
	if params["serviceTier"] != "fast" {
		t.Errorf("serviceTier = %v, want fast", params["serviceTier"])
	}
	if params["model"] != "gpt-5.4" || params["cwd"] != "/repo" {
		t.Errorf("model/cwd = %v/%v", params["model"], params["cwd"])
	}
}

// A model that does not accept fast mode must not receive it: Codex rejects the turn instead of
// ignoring the tier.
func TestCodexTurnParamsSkipFastForUnsupportedModels(t *testing.T) {
	params := codexTurnParams(codexTurnState{
		Model:         "some-other-model",
		ModeID:        "auto",
		FeatureValues: map[string]any{"fast_mode": true},
	})
	if params["serviceTier"] != "default" {
		t.Fatalf("unsupported speed must explicitly use Normal: %v", params)
	}
}

// An explicit provider option outranks the mode preset, which is how the provider sheet wins.
func TestCodexTurnParamsPreferProviderOptions(t *testing.T) {
	params := codexTurnParams(codexTurnState{
		ModeID: "full-access",
		ProviderOptions: map[string]any{
			"approval_policy":         "on-request",
			"sandbox_mode":            "read-only",
			"sandbox_workspace_write": map[string]any{"network_access": true},
		},
	})
	if params["approvalPolicy"] != nil {
		t.Errorf("approvalPolicy = %v, want the user's pin to win by omission", params["approvalPolicy"])
	}
	sandbox, _ := params["sandboxPolicy"].(map[string]any)
	if sandbox["type"] != "readOnly" {
		t.Errorf("sandboxPolicy = %v, want the pinned read-only mode", sandbox)
	}
}

func TestCodexSandboxPolicyWorkspaceWrite(t *testing.T) {
	policy := codexSandboxPolicy("workspace-write", map[string]any{
		"network_access":    true,
		"writable_roots":    []any{"/tmp/x"},
		"exclude_slash_tmp": true,
	})
	if policy["type"] != "workspaceWrite" || policy["networkAccess"] != true || policy["excludeSlashTmp"] != true {
		t.Fatalf("policy = %v", policy)
	}
	if !reflect.DeepEqual(policy["writableRoots"], []any{"/tmp/x"}) {
		t.Fatalf("writableRoots = %v", policy["writableRoots"])
	}
	// Defaults are explicit, not absent: Codex requires the object to be complete.
	empty := codexSandboxPolicy("workspace-write", nil)
	if empty["networkAccess"] != false || !reflect.DeepEqual(empty["writableRoots"], []any{}) {
		t.Fatalf("default policy = %v", empty)
	}
}

// Claude takes the daemon's system prompt and the thinking level as launch flags; no other channel
// exists for either.
func TestClaudeLaunchArgsCarrySystemPromptAndEffort(t *testing.T) {
	args := claudeLaunchArgs(LaunchConfig{
		Model:            "opus",
		ModeID:           "acceptEdits",
		ThinkingOptionID: "high",
		SystemPrompt:     "Always answer in Chinese.",
	})
	joined := strings.Join(args, "\x00")
	for _, want := range []string{"--model\x00opus", "--permission-mode\x00acceptEdits", "--effort\x00high", "--append-system-prompt\x00Always answer in Chinese."} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %v missing %q", args, want)
		}
	}
}

// A third-party Anthropic-compatible endpoint does not support Anthropic's server-side tools. The
// provider entry's disallowedTools must reach the CLI as deny rules, or the model keeps calling a
// tool the endpoint rejects.
func TestClaudeLaunchArgsCarryDisallowedTools(t *testing.T) {
	args := claudeLaunchArgs(LaunchConfig{
		Model:          "glm-5-turbo",
		ProviderConfig: map[string]any{"disallowedTools": []any{"WebSearch", "WebFetch"}},
	})
	joined := strings.Join(args, "\x00")
	if !strings.Contains(joined, "--disallowedTools\x00WebSearch\x00WebFetch") {
		t.Fatalf("args %v missing the deny rules", args)
	}
	// Absent or empty must not emit a bare flag the CLI would read as a positional prompt.
	for _, cfg := range []LaunchConfig{{Model: "opus"}, {Model: "opus", ProviderConfig: map[string]any{"disallowedTools": []any{}}}} {
		if strings.Contains(strings.Join(claudeLaunchArgs(cfg), " "), "--disallowedTools") {
			t.Fatalf("empty disallowedTools produced a flag: %v", claudeLaunchArgs(cfg))
		}
	}
}

// Per-agent provider options (config.options) reach Claude as launch flags and a merged --settings
// JSON. Before this they were silently dropped, so the SDK's documented options did nothing.
func TestClaudeLaunchArgsCarryProviderOptions(t *testing.T) {
	args := claudeLaunchArgs(LaunchConfig{
		Model: "opus",
		ProviderOptions: map[string]any{
			"allowedTools":          []any{"Read", "Bash(git log *)"},
			"disallowedTools":       []any{"WebFetch"},
			"additionalDirectories": []any{"/Users/me/dev/lib"},
			"settings":              map[string]any{"permissions": map[string]any{"deny": []any{"Read(.env)"}}},
			"sandbox":               map[string]any{"enabled": true},
		},
		ProviderConfig: map[string]any{"disallowedTools": []any{"WebSearch", "WebFetch"}},
	})
	joined := strings.Join(args, "\x00")
	if !strings.Contains(joined, "--allowedTools\x00Read\x00Bash(git log *)") {
		t.Fatalf("args %v missing --allowedTools", args)
	}
	if !strings.Contains(joined, "--add-dir\x00/Users/me/dev/lib") {
		t.Fatalf("args %v missing --add-dir", args)
	}
	// Per-agent deny rules come first, provider-level rules append, duplicates drop once.
	if !strings.Contains(joined, "--disallowedTools\x00WebFetch\x00WebSearch") {
		t.Fatalf("args %v missing merged deny rules", args)
	}
	// settings and sandbox merge into one --settings JSON the CLI consumes itself.
	idx := -1
	for i, arg := range args {
		if arg == "--settings" {
			idx = i + 1
		}
	}
	if idx < 0 || idx >= len(args) {
		t.Fatalf("args %v missing --settings", args)
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(args[idx]), &settings); err != nil {
		t.Fatalf("--settings not JSON: %v", err)
	}
	if _, ok := settings["permissions"]; !ok {
		t.Fatalf("--settings missing nested settings.permissions: %v", settings)
	}
	if sandbox, ok := settings["sandbox"].(map[string]any); !ok || sandbox["enabled"] != true {
		t.Fatalf("--settings missing sandbox: %v", settings)
	}
}

// "off" and "default" are BySpace option ids, not Claude effort levels: passing them makes the CLI
// reject the launch.
func TestClaudeLaunchArgsSkipNonEffortThinking(t *testing.T) {
	for _, thinking := range []string{"off", "default", ""} {
		args := claudeLaunchArgs(LaunchConfig{ThinkingOptionID: thinking, Model: "opus"})
		if strings.Contains(strings.Join(args, " "), "--effort") {
			t.Fatalf("thinking %q produced --effort: %v", thinking, args)
		}
	}
}

func TestClaudeLaunchArgsIndependentUltracodeOffOverridesLegacy(t *testing.T) {
	args := claudeLaunchArgs(LaunchConfig{
		Model: "claude-opus-5-5", ThinkingOptionID: "ultracode",
		FeatureValues:   map[string]any{"ultracode": false},
		ProviderOptions: map[string]any{"independentUltracode": true},
	})
	if !strings.Contains(strings.Join(args, "\x00"), `"ultracode":false`) {
		t.Fatalf("explicit Off lost to the legacy thinking ID: %v", args)
	}
}

func TestClaudeLaunchArgsUltracodeSettings(t *testing.T) {
	for _, tt := range []struct {
		name        string
		model       string
		thinking    string
		independent bool
		features    map[string]any
		options     map[string]any
		wantEffort  string
		wantSetting any
	}{
		{"off", "claude-opus-5-5", "xhigh", true, map[string]any{"ultracode": false}, nil, "xhigh", false},
		{"reset", "claude-opus-5-5", "xhigh", true, nil, nil, "xhigh", nil},
		{"on", "claude-opus-5-5", "xhigh", true, map[string]any{"ultracode": true}, nil, "xhigh", true},
		{"medium on", "claude-opus-5-5", "medium", true, map[string]any{"ultracode": true}, nil, "medium", true},
		{"high on", "claude-opus-5-5", "high", true, map[string]any{"ultracode": true}, nil, "high", true},
		{"unconverted legacy", "claude-opus-5-5", "ultracode", true, nil, nil, "xhigh", true},
		{"provider option off wins", "claude-opus-5-5", "ultracode", true, map[string]any{"ultracode": true}, map[string]any{"ultracode": false}, "xhigh", false},
		{"older legacy", "claude-opus-4-8", "ultracode", false, map[string]any{"ultracode": false}, nil, "xhigh", true},
		{"older high ignores independent on", "claude-opus-4-8", "high", false, map[string]any{"ultracode": true}, nil, "high", nil},
		{"unsupported", "claude-opus-4-6", "high", true, map[string]any{"ultracode": true}, nil, "high", nil},
		{"unsupported legacy", "claude-haiku-4-5", "ultracode", true, map[string]any{"ultracode": true}, nil, "xhigh", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options := map[string]any{"independentUltracode": tt.independent}
			for key, value := range tt.options {
				options[key] = value
			}
			cfg, err := effectiveLaunchConfig(LaunchConfig{
				Provider: "claude", Model: tt.model, ThinkingOptionID: tt.thinking,
				FeatureValues: tt.features, ProviderOptions: options,
			})
			if err != nil {
				t.Fatal(err)
			}
			args := claudeLaunchArgs(cfg)
			effortIndex := slices.Index(args, "--effort")
			if effortIndex < 0 || args[effortIndex+1] != tt.wantEffort {
				t.Fatalf("effort: want %q, args %v", tt.wantEffort, args)
			}
			settings := map[string]any{}
			if index := slices.Index(args, "--settings"); index >= 0 {
				if err := json.Unmarshal([]byte(args[index+1]), &settings); err != nil {
					t.Fatal(err)
				}
			}
			if settings["ultracode"] != tt.wantSetting {
				t.Fatalf("Ultracode: want %v, settings %v, args %v", tt.wantSetting, settings, args)
			}
		})
	}
}

func TestClaudeLaunchArgsUltracode(t *testing.T) {
	args := claudeLaunchArgs(LaunchConfig{
		Model: "claude-opus-5-5", ThinkingOptionID: "medium",
		FeatureValues:   map[string]any{"ultracode": true},
		ProviderOptions: map[string]any{"independentUltracode": true},
	})
	joined := strings.Join(args, "\x00")
	if !strings.Contains(joined, `--settings`+"\x00"+`{"ultracode":true}`) {
		t.Fatalf("independent Ultracode missing from settings: %v", args)
	}

	legacy := claudeLaunchArgs(LaunchConfig{Model: "claude-opus-5-5", ThinkingOptionID: "ultracode"})
	legacyJoined := strings.Join(legacy, "\x00")
	if !strings.Contains(legacyJoined, "--effort\x00xhigh") || !strings.Contains(legacyJoined, "ultracode") {
		t.Fatalf("legacy Ultracode did not map to xhigh + setting: %v", legacy)
	}
}

// OpenCode takes the model, the agent (mode) and the thinking variant per message. Storing them on
// the session and never sending them left the pickers decorative.
func TestOpenCodePromptCarriesModelModeAndVariant(t *testing.T) {
	bodies := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/prompt_async") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			bodies <- body
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{\"parts\":[]}"))
	}))
	defer server.Close()

	session := &OpenCodeSession{
		baseURL:       server.URL,
		version:       1,
		sessionID:     "s1",
		httpClient:    server.Client(),
		model:         "claude-sonnet-4-5",
		modelProvider: "anthropic",
		modeID:        "build",
		thinking:      "high",
	}
	if err := session.Prompt(context.Background(), "hi", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-bodies:
		model, _ := body["model"].(map[string]any)
		if model["providerID"] != "anthropic" || model["modelID"] != "claude-sonnet-4-5" {
			t.Fatalf("model = %v", body["model"])
		}
		if body["agent"] != "build" || body["variant"] != "high" {
			t.Fatalf("agent/variant = %v/%v", body["agent"], body["variant"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no message was sent")
	}
}

// Codex carries plan mode and the daemon's system prompt inside a collaboration mode. The list is
// Codex's own, so both the choice and the settings have to come from what it answered.
func TestCodexTurnParamsCarryCollaborationMode(t *testing.T) {
	modes := parseCodexCollaborationModes(map[string]any{"data": []any{
		map[string]any{"name": "Default", "mode": "code", "model": "gpt-5.4", "reasoning_effort": "medium"},
		map[string]any{"name": "Plan", "mode": "plan", "developer_instructions": "read only"},
	}})
	if len(modes) != 2 {
		t.Fatalf("modes = %+v", modes)
	}

	params := codexTurnParams(codexTurnState{
		Model:              "gpt-5.4",
		Thinking:           "high",
		SystemPrompt:       "Always answer in Chinese.",
		FeatureValues:      map[string]any{"plan_mode": true},
		CollaborationModes: modes,
	})
	collab, _ := params["collaborationMode"].(map[string]any)
	if collab["mode"] != "plan" {
		t.Fatalf("collaborationMode = %v, want the plan entry", collab)
	}
	settings, _ := collab["settings"].(map[string]any)
	instructions, _ := settings["developer_instructions"].(string)
	if !strings.Contains(instructions, "read only") || !strings.Contains(instructions, "Always answer in Chinese.") {
		t.Fatalf("developer_instructions = %q", instructions)
	}
	if settings["model"] != "gpt-5.4" || settings["reasoning_effort"] != "high" {
		t.Fatalf("settings = %v", settings)
	}

	// Without the toggle the ordinary working mode is chosen.
	plain := codexTurnParams(codexTurnState{Model: "gpt-5.4", CollaborationModes: modes})
	plainCollab, _ := plain["collaborationMode"].(map[string]any)
	if plainCollab["mode"] != "code" {
		t.Fatalf("collaborationMode = %v, want the working entry", plainCollab)
	}
}

// A Codex build that answers no collaboration modes must still get a usable turn.
func TestCodexTurnParamsWithoutCollaborationModes(t *testing.T) {
	params := codexTurnParams(codexTurnState{Model: "gpt-5.4"})
	if _, has := params["collaborationMode"]; has {
		t.Fatalf("collaborationMode sent without a list: %v", params)
	}
}

// Claude's Fast toggle is a settings flag, and only for models that accept it.
func TestClaudeLaunchArgsCarryFastMode(t *testing.T) {
	args := claudeLaunchArgs(LaunchConfig{
		Model:         "claude-opus-5",
		FeatureValues: map[string]any{"fast_mode": true},
	})
	if !strings.Contains(strings.Join(args, "\x00"), "--settings\x00{\"fastMode\":true}") {
		t.Fatalf("args %v missing fast mode settings", args)
	}
	unsupported := claudeLaunchArgs(LaunchConfig{
		Model:         "some-other-model",
		FeatureValues: map[string]any{"fast_mode": true},
	})
	if strings.Contains(strings.Join(unsupported, " "), "fastMode") {
		t.Fatalf("fast mode sent for a model that does not support it: %v", unsupported)
	}
}

func TestClaudeThinkingModesOutsideLiveEffortNeedRestart(t *testing.T) {
	session := &ClaudeSession{}
	err := session.SetThinkingLevel(context.Background(), "off")
	if !errors.Is(err, ErrSettingNeedsRestart) {
		t.Fatalf("error %v must tell the daemon a relaunch applies it", err)
	}
}

// The context ring reads used = everything the model saw: fresh input plus both cache buckets.
// Counting only input_tokens showed a nearly empty window on a long conversation.
func TestClaudeUsageCountsCacheAsContext(t *testing.T) {
	session := &ClaudeSession{model: "claude-opus-5"}
	session.captureClaudeUsageLocked(map[string]any{"message": map[string]any{"usage": map[string]any{
		"input_tokens":                float64(100),
		"cache_creation_input_tokens": float64(200),
		"cache_read_input_tokens":     float64(300),
		"output_tokens":               float64(40),
	}}})

	usage := session.Usage(context.Background())
	if usage == nil {
		t.Fatal("no usage captured")
	}
	if usage.InputTokens != 600 || usage.CachedInputTokens != 300 || usage.OutputTokens != 40 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.ContextWindowUsedTokens == nil || *usage.ContextWindowUsedTokens != 600 {
		t.Fatalf("used = %v", usage.ContextWindowUsedTokens)
	}
	if usage.ContextWindowMaxTokens == nil || *usage.ContextWindowMaxTokens != 1_000_000 {
		t.Fatalf("max = %v, want the manifest's window", usage.ContextWindowMaxTokens)
	}
}

// The result event totals the turn; it supplies the cost and never overwrites the per-request
// numbers.
func TestClaudeResultEventAddsCostOnly(t *testing.T) {
	session := &ClaudeSession{model: "claude-opus-5"}
	session.captureClaudeUsageLocked(map[string]any{"message": map[string]any{"usage": map[string]any{
		"input_tokens": float64(10), "output_tokens": float64(5),
	}}})
	session.captureClaudeResultLocked(map[string]any{
		"total_cost_usd": float64(0.25),
		"usage":          map[string]any{"input_tokens": float64(9999)},
	})

	usage := session.Usage(context.Background())
	if usage == nil || usage.InputTokens != 10 || usage.TotalCostUSD != 0.25 {
		t.Fatalf("usage = %+v", usage)
	}
}

// OpenCode reports usage per step; the ring needs the sum of every bucket, and the cost adds up
// across the steps of one turn.
func TestOpenCodeUsageFromStepFinishParts(t *testing.T) {
	usage := openCodeUsageFromParts([]any{
		map[string]any{"type": "text", "text": "hello"},
		map[string]any{"type": "step-finish", "cost": float64(0.1), "tokens": map[string]any{
			"input": float64(100), "output": float64(20), "reasoning": float64(5),
			"cache": map[string]any{"read": float64(300), "write": float64(50)},
		}},
		map[string]any{"type": "step-finish", "cost": float64(0.2), "tokens": map[string]any{
			"input": float64(10), "output": float64(5),
		}},
	})
	if usage == nil {
		t.Fatal("no usage parsed")
	}
	if usage.ContextWindowUsedTokens == nil || *usage.ContextWindowUsedTokens != 15 {
		t.Fatalf("used = %v, want the last step's sum", usage.ContextWindowUsedTokens)
	}
	if usage.CachedInputTokens != 0 || usage.InputTokens != 10 || usage.OutputTokens != 5 {
		t.Fatalf("usage = %+v", usage)
	}
	if math.Abs(usage.TotalCostUSD-0.3) > 1e-9 {
		t.Fatalf("cost = %v, want both steps", usage.TotalCostUSD)
	}
}

// ACP returns usage on the prompt result, and spells the cache bucket differently.
func TestACPUsageFromPromptResult(t *testing.T) {
	usage := acpUsageFromResult(map[string]any{"usage": map[string]any{
		"inputTokens":      float64(120),
		"outputTokens":     float64(30),
		"cachedReadTokens": float64(400),
	}})
	if usage == nil || usage.InputTokens != 120 || usage.OutputTokens != 30 || usage.CachedInputTokens != 400 {
		t.Fatalf("usage = %+v", usage)
	}
	if acpUsageFromResult(map[string]any{}) != nil {
		t.Fatal("a result without usage must yield nil")
	}
}

// The CLI announces its commands on the init message; a hardcoded list hid the user's skills.
func TestClaudeCommandsFromInit(t *testing.T) {
	commands := claudeCommandsFromInit(map[string]any{
		"subtype":        "init",
		"slash_commands": []any{"/compact", "my-skill", ""},
	})
	if len(commands) != 2 || commands[0].Name != "compact" || commands[1].Name != "my-skill" {
		t.Fatalf("commands = %+v", commands)
	}
	if claudeCommandsFromInit(map[string]any{"subtype": "other"}) != nil {
		t.Fatal("only the init message announces commands")
	}
}

// OpenCode keeps its command list server-side; a hardcoded answer hid project commands.
func TestOpenCodeCommandsFromServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/command":
			if got := r.URL.Query().Get("directory"); got != "/repo" {
				t.Errorf("directory = %q", got)
			}
		case "/skill":
			if got := r.URL.Query().Get("directory"); got != "/repo" || r.URL.Query().Get("location[directory]") != "" {
				t.Errorf("skill directory = %q (raw %q)", got, r.URL.RawQuery)
			}
		default:
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"name":"review","description":"Review the diff","hints":["<path>"]},
			{"name":"my-skill","source":"skill"}
		]`))
	}))
	defer server.Close()

	session := &OpenCodeSession{baseURL: server.URL, cwd: "/repo", httpClient: server.Client()}
	commands, err := session.GetCommands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 3 {
		t.Fatalf("commands = %+v; skills must not be duplicated by /command and /skill", commands)
	}
	if commands[0].Name != "review" || commands[0].Kind != "command" || commands[0].ArgumentHint != "<path>" {
		t.Fatalf("commands = %+v", commands)
	}
	if commands[1].Name != "review" || commands[1].Kind != "skill" || commands[2].Name != "my-skill" || commands[2].Kind != "skill" {
		t.Fatalf("commands = %+v", commands)
	}
}
