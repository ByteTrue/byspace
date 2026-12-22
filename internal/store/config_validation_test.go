package store

import (
	"strings"
	"testing"
)

// The settings page writes this structure wholesale; a malformed entry accepted silently then
// fails at the point of use, where the message says nothing about the settings that caused it.
func TestValidateDaemonConfigAcceptsValid(t *testing.T) {
	valid := []map[string]any{
		{},
		{"autoArchiveAfterMerge": true},
		{"agentProfiles": []any{
			map[string]any{"name": "fast", "provider": "pi", "model": "x", "systemPrompt": "Be concise."},
			map[string]any{"name": "careful", "provider": "claude"},
		}},
		{"agentProfiles": map[string]any{"fast": map[string]any{"provider": "pi"}}},
		{"providers": map[string]any{
			"zai":    map[string]any{"command": "/usr/local/bin/zai"},
			"cursor": map[string]any{"extends": "acp"},
			"custom": map[string]any{"baseUrl": "https://api.example"},
			// The app writes `command` as an argv list, which is what the wire schema declares
			// (`z.array(z.string().min(1)).min(1)`). Reading only the string form rejected every
			// provider edit that set a command.
			"argv": map[string]any{"command": []any{"node", "./agent.mjs"}},
		}},
		{"network": map[string]any{"tcpPort": float64(6778), "allowLanAccess": false}},
		{"keepAwake": "display"},
		{"startAtLogin": false},
		{"update": map[string]any{"autoCheck": true, "autoDownload": false, "idleAutoRestart": true, "checkIntervalMinutes": float64(360)}},
		// A patch carries only the preferences the user touched.
		{"update": map[string]any{"autoDownload": true}},
		{"relay": map[string]any{"enabled": true, "endpoint": "relay.example.com:443"}},
		// Unknown keys are allowed: a newer client may send fields this build does not know, and
		// rejecting them would refuse a config the UI itself produced.
		{"somethingFromTheFuture": map[string]any{"x": 1}},
	}
	for i, cfg := range valid {
		if err := ValidateDaemonConfig(cfg); err != nil {
			t.Fatalf("case %d should be valid: %v", i, err)
		}
	}
}

func TestValidateDaemonConfigRejectsBadShapes(t *testing.T) {
	invalid := []map[string]any{
		{"autoArchiveAfterMerge": "yes"},
		{"agentProfiles": "nope"},
		{"agentProfiles": []any{map[string]any{"provider": "pi"}}},                         // no name
		{"agentProfiles": []any{map[string]any{"name": ""}}},                               // empty name
		{"agentProfiles": []any{map[string]any{"name": "a"}, map[string]any{"name": "a"}}}, // duplicate
		{"agentProfiles": []any{map[string]any{"name": "a", "provider": ""}}},              // empty provider
		{"providers": "nope"},
		{"providers": map[string]any{"x": "nope"}},
		{"providers": map[string]any{"x": map[string]any{}}}, // no way to launch
		{"network": map[string]any{"tcpPort": float64(0)}},
		{"network": map[string]any{"tcpPort": float64(70000)}},
		{"network": map[string]any{"allowLanAccess": "yes"}},
		{"relay": map[string]any{"enabled": "yes"}},
		{"relay": map[string]any{"endpoint": "no-port"}},
		{"keepAwake": "sometimes"},
		{"startAtLogin": "yes"},
		{"update": "nope"},
		{"update": map[string]any{"autoCheck": "yes"}},
		{"update": map[string]any{"idleAutoRestart": 1}},
		{"update": map[string]any{"checkIntervalMinutes": float64(0)}},
		{"update": map[string]any{"checkIntervalMinutes": "360"}},
	}
	for i, cfg := range invalid {
		if err := ValidateDaemonConfig(cfg); err == nil {
			t.Fatalf("case %d should have been rejected: %#v", i, cfg)
		}
	}
}

func TestValidateDaemonConfigRejectsNonObjectKeyedProfiles(t *testing.T) {
	entries := []struct {
		name  string
		value any
	}{
		{name: "null", value: nil},
		{name: "string", value: "pi"},
		{name: "list", value: []any{map[string]any{"provider": "pi"}}},
		{name: "number", value: float64(42)},
	}
	for _, entry := range entries {
		t.Run(entry.name, func(t *testing.T) {
			err := ValidateDaemonConfig(map[string]any{
				"agentProfiles": map[string]any{"fast": entry.value},
			})
			if err == nil || !strings.Contains(err.Error(), "agentProfiles.fast: must be an object") {
				t.Fatalf("expected keyed profile object error, got %v", err)
			}
		})
	}
}

// A duplicate profile id silently shadows the earlier one: the user edits one and watches the
// other take effect.
func TestValidateDaemonConfigNamesTheDuplicate(t *testing.T) {
	err := ValidateDaemonConfig(map[string]any{
		"agentProfiles": []any{
			map[string]any{"name": "fast"}, map[string]any{"name": "fast"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "fast") {
		t.Fatalf("message should name the duplicate: %v", err)
	}
}

// The relay client needs host and port; a bare host silently connects to nothing.
func TestValidateDaemonConfigRelayEndpointNeedsPort(t *testing.T) {
	err := ValidateDaemonConfig(map[string]any{"relay": map[string]any{"endpoint": "relay.example.com"}})
	if err == nil || !strings.Contains(err.Error(), "host:port") {
		t.Fatalf("message should say what is expected: %v", err)
	}
}

func TestValidateDaemonConfigMetadataGeneration(t *testing.T) {
	if err := ValidateDaemonConfig(map[string]any{
		"metadataGeneration": map[string]any{
			"providers":    []any{map[string]any{"provider": "pi"}},
			"instructions": "Write in Simplified Chinese.",
		},
	}); err != nil {
		t.Fatalf("valid metadataGeneration rejected: %v", err)
	}
	if err := ValidateDaemonConfig(map[string]any{
		"metadataGeneration": map[string]any{"instructions": float64(1)},
	}); err == nil || !strings.Contains(err.Error(), "metadataGeneration.instructions") {
		t.Fatalf("non-string instructions error = %v", err)
	}
}
