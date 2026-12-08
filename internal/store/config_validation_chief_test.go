package store

import (
	"strings"
	"testing"
)

func baseChiefConfigForValidationTests() map[string]any {
	return map[string]any{
		"agentProfiles": []any{
			map[string]any{"id": "p-fast", "name": "Fast Coder", "provider": "pi", "tier": "fast"},
			map[string]any{"id": "p-std", "name": "Standard Coder", "provider": "codex"},
			map[string]any{"id": "p-strong", "name": "Strong Reviewer", "provider": "claude", "tier": "strong"},
		},
		"providers": map[string]any{
			"custom": map[string]any{"command": []any{"custom-agent"}},
		},
		"chief": map[string]any{
			"provider": "pi",
			"model":    "anthropic/claude-sonnet-4-5",
			"thinking": "medium",
			"mode":     "yolo",
			"telegram": map[string]any{
				"enabled":       true,
				"token":         "123456:ABC-DEF",
				"allowFrom":     []any{"10001"},
				"groupReplyAll": false,
				"showThinking":  true,
				"showTools":     true,
			},
			"heartbeat": map[string]any{
				"enabled":      true,
				"intervalMins": 30,
			},
			"dream": map[string]any{
				"enabled":       true,
				"intervalHours": 6,
				"minEntries":    6,
			},
		},
	}
}

func TestValidateEffectiveDaemonConfigAcceptsValidMergedPatches(t *testing.T) {
	existing := baseChiefConfigForValidationTests()

	cases := []struct {
		name   string
		patch  map[string]any
		served map[string]bool
	}{
		{
			name:  "nil patch against valid existing",
			patch: nil,
		},
		{
			name:  "partial provider toggle preserves existing launch command",
			patch: map[string]any{"providers": map[string]any{"custom": map[string]any{"enabled": false}}},
		},
		{
			name:  "switching chief provider to opencode",
			patch: map[string]any{"chief": map[string]any{"provider": "opencode", "model": "openai/gpt-5"}},
		},
		{
			name: "derived Chief provider with workspace and provider options",
			patch: map[string]any{
				"providers": map[string]any{"chief-opencode": map[string]any{"extends": "opencode", "command": []any{"opencode"}}},
				"chief": map[string]any{
					"provider": "chief-opencode", "workspace": "~/chief-custom",
					"providerOptions": map[string]any{"agent": "reviewer"},
				},
			},
		},
		{
			name:  "clearing entire chief block with null",
			patch: map[string]any{"chief": nil},
		},
		{
			name:  "pinned chief timezone",
			patch: map[string]any{"chief": map[string]any{"timezone": "Asia/Shanghai", "timezoneMode": "manual"}},
		},
		{
			name:  "dream cron and model override",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"cron": "0 3 * * *", "modelOverride": "anthropic/claude-haiku-4-5"}}},
		},
		{
			name:  "dream cron descriptor",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"cron": "@daily"}}},
		},
		{
			name:  "dream cron cleared with an empty string",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"cron": ""}}},
		},
		{
			name:  "stale dream minimum entries key",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"minEntries": 6}}},
		},
		{
			name:  "stale dream minimum entries key with a nonsense value",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"minEntries": "six"}}},
		},
		{
			name:  "automatic chief timezone without a zone",
			patch: map[string]any{"chief": map[string]any{"timezone": "", "timezoneMode": "auto"}},
		},
		{
			name:  "chief idle archive window",
			patch: map[string]any{"chief": map[string]any{"sessionTtlMinutes": 5}},
		},
		{
			name:  "chief idle archive window through its alias",
			patch: map[string]any{"chief": map[string]any{"idleCompactAfterMinutes": 7}},
		},
		{
			name:  "chief idle archive window of zero turns it off",
			patch: map[string]any{"chief": map[string]any{"sessionTtlMinutes": 0}},
		},
		{
			name:   "served scripted provider toggle",
			patch:  map[string]any{"providers": map[string]any{"mock": map[string]any{"enabled": false}}},
			served: map[string]bool{"mock": true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateEffectiveDaemonConfig(existing, tc.patch, tc.served); err != nil {
				t.Fatalf("expected valid merged config, got %v", err)
			}
		})
	}
}

func TestValidateEffectiveDaemonConfigRejectsInvalidChiefShapes(t *testing.T) {
	existing := baseChiefConfigForValidationTests()

	invalid := []struct {
		name  string
		patch map[string]any
		want  string
	}{
		{
			name:  "empty chief provider",
			patch: map[string]any{"chief": map[string]any{"provider": "  "}},
			want:  "chief.provider",
		},
		{
			name:  "non-object chief provider options",
			patch: map[string]any{"chief": map[string]any{"providerOptions": []any{"agent"}}},
			want:  "chief.providerOptions",
		},
		{
			name:  "non-boolean telegram enabled",
			patch: map[string]any{"chief": map[string]any{"telegram": map[string]any{"enabled": "yes"}}},
			want:  "chief.telegram.enabled",
		},
		{
			name:  "negative heartbeat interval",
			patch: map[string]any{"chief": map[string]any{"heartbeat": map[string]any{"intervalMins": 0}}},
			want:  "chief.heartbeat.intervalMins",
		},
		{
			name:  "negative dream interval",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"intervalHours": -1}}},
			want:  "chief.dream.intervalHours",
		},
		{
			name:  "malformed dream cron",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"cron": "not a cron"}}},
			want:  "chief.dream.cron",
		},
		{
			name:  "non-string dream cron",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"cron": 5}}},
			want:  "chief.dream.cron",
		},
		{
			name:  "non-string dream model override",
			patch: map[string]any{"chief": map[string]any{"dream": map[string]any{"modelOverride": 5}}},
			want:  "chief.dream.modelOverride",
		},
		{
			name:  "empty allowFrom item",
			patch: map[string]any{"chief": map[string]any{"telegram": map[string]any{"allowFrom": []any{""}}}},
			want:  "chief.telegram.allowFrom",
		},
		{
			name:  "unknown chief timezone",
			patch: map[string]any{"chief": map[string]any{"timezone": "Mars/Olympus"}},
			want:  "chief.timezone",
		},
		{
			name:  "chief timezone named Local",
			patch: map[string]any{"chief": map[string]any{"timezone": "Local"}},
			want:  "chief.timezone",
		},
		{
			name:  "non-string chief timezone",
			patch: map[string]any{"chief": map[string]any{"timezone": 8}},
			want:  "chief.timezone",
		},
		{
			name:  "unknown chief timezone mode",
			patch: map[string]any{"chief": map[string]any{"timezoneMode": "sometimes"}},
			want:  "chief.timezoneMode",
		},
		{
			name:  "non-string chief timezone mode",
			patch: map[string]any{"chief": map[string]any{"timezoneMode": true}},
			want:  "chief.timezoneMode",
		},
		{
			name:  "negative chief idle archive window",
			patch: map[string]any{"chief": map[string]any{"sessionTtlMinutes": -1}},
			want:  "chief.sessionTtlMinutes",
		},
		{
			name:  "fractional chief idle archive window",
			patch: map[string]any{"chief": map[string]any{"sessionTtlMinutes": 1.5}},
			want:  "chief.sessionTtlMinutes",
		},
		{
			name:  "non-numeric chief idle archive window",
			patch: map[string]any{"chief": map[string]any{"sessionTtlMinutes": "15"}},
			want:  "chief.sessionTtlMinutes",
		},
		{
			name:  "negative chief idle archive window alias",
			patch: map[string]any{"chief": map[string]any{"idleCompactAfterMinutes": -1}},
			want:  "chief.idleCompactAfterMinutes",
		},
		{
			name:  "fractional chief idle archive window alias",
			patch: map[string]any{"chief": map[string]any{"idleCompactAfterMinutes": 0.5}},
			want:  "chief.idleCompactAfterMinutes",
		},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateEffectiveDaemonConfig(existing, tc.patch, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}
