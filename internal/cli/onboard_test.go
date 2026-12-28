package cli

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// The scheme implies useTls and the scheme has to be read before the port is defaulted, so a
// wss:// URL without a port is TLS on 443 while an http:// one is plain on 80.
func TestParseRelayEndpoint(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantTLS bool
	}{
		{"relay.example.com", "relay.example.com:443", true},
		{"relay.example.com:8080", "relay.example.com:8080", false},
		{"wss://relay.example.com", "relay.example.com:443", true},
		{"ws://relay.example.com", "relay.example.com:80", false},
		{"https://relay.example.com", "relay.example.com:443", true},
		{"http://relay.example.com", "relay.example.com:80", false},
		{"wss://relay.example.com/", "relay.example.com:443", true},
		{"wss://relay.example.com/ws", "relay.example.com:443", true},
		{"ws://relay.example.com:8080/path", "relay.example.com:8080", false},
		{"[::1]:8080", "[::1]:8080", false},
		{"ws://[::1]:9000", "[::1]:9000", false},
		{"localhost:443", "localhost:443", true},
	}
	for _, tc := range cases {
		got, err := parseRelayEndpoint(tc.in)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if got.endpoint != tc.want || got.useTLS != tc.wantTLS {
			t.Fatalf("%q → %+v, want %s tls=%v", tc.in, got, tc.want, tc.wantTLS)
		}
	}
}

// A bare IPv6 address is ambiguous with host:port, so it is rejected with the fix in the message.
func TestParseRelayEndpointRejectsBadValues(t *testing.T) {
	for _, bad := range []string{
		"", "   ", "host:0", "host:70000", "host:abc", "::1", "http://", "[::1",
	} {
		if _, err := parseRelayEndpoint(bad); err == nil {
			t.Fatalf("%q should have been rejected", bad)
		}
	}
}

// Contradictory flags are rejected rather than resolved by precedence: silently picking one
// leaves the user with a config they did not ask for.
func TestOnboardRejectsContradictions(t *testing.T) {
	if err := runOnboard([]string{"--listen", "127.0.0.1:1", "--port", "2"}, &discardWriter{}); err == nil {
		t.Fatal("--listen with --port must be rejected")
	}
	if err := runOnboard([]string{"--no-relay", "--relay-endpoint", "x:1"}, &discardWriter{}); err == nil {
		t.Fatal("--no-relay with --relay-endpoint must be rejected")
	}
	if err := runOnboard([]string{"--relay", "--no-relay"}, &discardWriter{}); err == nil {
		t.Fatal("--relay with --no-relay must be rejected")
	}
	if err := runOnboard([]string{"--relay", "--relay-endpoint", "x:1"}, &discardWriter{}); err == nil {
		t.Fatal("--relay with --relay-endpoint must be rejected")
	}
}

// The hook shim must be silent when it is not running inside a BySpace terminal: it fires on
// every prompt in the user's own shell otherwise.
func TestRunHooksSilentOutsideBySpaceTerminal(t *testing.T) {
	t.Setenv("BYSPACE_TERMINAL_ID", "")
	t.Setenv("BYSPACE_ACTIVITY_TOKEN", "")
	t.Setenv("BYSPACE_TERMINAL_ACTIVITY_URL", "")
	w := &discardWriter{}
	if err := runHooks([]string{"pi", "agent_start"}, w); err != nil {
		t.Fatalf("must not error: %v", err)
	}
	if len(w.written) != 0 {
		t.Fatalf("must not print: %q", w.written)
	}
}

// An unknown event is ignored rather than reported as running, which would leave the indicator
// stuck on for a provider whose events we do not understand.
func TestHookEventStatesCoverKnownProviders(t *testing.T) {
	for _, provider := range []string{"pi", "claude", "codex", "opencode"} {
		states, ok := hookEventStates[provider]
		if !ok || len(states) == 0 {
			t.Fatalf("%s has no event mapping", provider)
		}
		for event, state := range states {
			switch state {
			case "running", "idle", "needs-input":
			default:
				t.Fatalf("%s/%s → %q, not an activity state", provider, event, state)
			}
		}
	}
}

func TestRunHooksClaudeNotification(t *testing.T) {
	reports := make(chan map[string]string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report map[string]string
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
		}
		select {
		case reports <- report:
		default:
			t.Error("duplicate activity report")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	t.Setenv("BYSPACE_TERMINAL_ACTIVITY_URL", server.URL)
	t.Setenv("BYSPACE_TERMINAL_ID", "fixture")
	t.Setenv("BYSPACE_ACTIVITY_TOKEN", "fixture-token")

	prompt := `{"notification_type":"idle_prompt"}`
	for _, tc := range []struct {
		name, payload, want string
	}{
		{"permission", `{"notification_type":"permission_prompt","message":"Allow?"}`, "needs-input"},
		{"idle", `{"notification_type":"idle_prompt"}`, "needs-input"},
		{"unrelated", `{"notification_type":"auth_success"}`, ""},
		{"message only", `{"message":"permission_prompt"}`, ""},
		{"wrong type", `{"notification_type":true}`, ""},
		{"malformed", `{"notification_type":"idle_prompt"} garbage`, ""},
		{"empty", "", ""},
		{"truncated suffix", prompt + strings.Repeat(" ", (1<<20)-len(prompt)) + "garbage", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input, err := os.CreateTemp(t.TempDir(), "stdin")
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			if _, err := input.WriteString(tc.payload); err != nil {
				t.Fatal(err)
			}
			if _, err := input.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			original := os.Stdin
			os.Stdin = input
			defer func() { os.Stdin = original }()
			var output discardWriter
			if err := runHooks([]string{"claude", "Notification"}, &output); err != nil {
				t.Fatal(err)
			}
			if len(output.written) != 0 {
				t.Fatalf("unexpected hook output %q", output.written)
			}
			checkClaudeNotificationReport(t, reports, tc.want)
		})
	}
}

func checkClaudeNotificationReport(t *testing.T, reports <-chan map[string]string, state string) {
	t.Helper()
	var got, want map[string]string
	select {
	case got = <-reports:
	default:
	}
	if state != "" {
		want = map[string]string{
			"provider": "claude", "event": "Notification", "state": state,
			"terminalId": "fixture", "token": "fixture-token",
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("activity report %v, want %v", got, want)
	}
}

type discardWriter struct{ written []byte }

func (w *discardWriter) Write(p []byte) (int, error) {
	w.written = append(w.written, p...)
	return len(p), nil
}

func TestOnboardAddsAndUpdatesPersistedRelayEndpoints(t *testing.T) {
	homeDir := t.TempDir()
	var out discardWriter
	if err := runOnboard([]string{"--home", homeDir, "--relay-endpoint", "wss://relay.example.com", "--web-origin", "https://web.example.com/"}, &out); err != nil {
		t.Fatal(err)
	}
	cfg := loadStoredConfig(t, homeDir)
	endpoints := storedEndpoints(t, cfg)
	if len(endpoints) != 2 {
		t.Fatalf("endpoints = %+v, want official + added", endpoints)
	}
	if endpoints[0].ID != "relay_official" || endpoints[0].Enabled {
		t.Fatalf("official endpoint = %+v, want disabled default", endpoints[0])
	}
	if endpoints[1].Address != "relay.example.com:443" || !endpoints[1].UseTLS || !endpoints[1].Enabled {
		t.Fatalf("added endpoint = %+v", endpoints[1])
	}
	app, _ := cfg["app"].(map[string]any)
	if got := app["baseUrl"]; got != "https://web.example.com" {
		t.Fatalf("app.baseUrl = %#v, want canonical Web base URL", app)
	}
	cors, _ := cfg["daemon"].(map[string]any)["cors"].(map[string]any)
	origins, _ := cors["allowedOrigins"].([]any)
	if len(origins) != 1 || origins[0] != "https://web.example.com" {
		t.Fatalf("cors.allowedOrigins = %#v, want canonical trimmed origin", cors["allowedOrigins"])
	}
	offers, err := buildOfflinePairingOffers("0.21.0", homeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(offers) != 1 {
		t.Fatalf("offers = %+v, want the enabled endpoint", offers)
	}
	if origin, _, _ := decodeOffer(t, offers[0].URL); origin != "https://web.example.com" {
		t.Fatalf("pairing origin = %q, want the onboarded Web base URL", origin)
	}

	// A second endpoint is added without replacing the first, and an equivalent spelling updates
	// the existing entry instead of duplicating it.
	if err := runOnboard([]string{"--home", homeDir, "--relay-endpoint", "ws://vps.example.com:8080"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	endpoints = storedEndpoints(t, loadStoredConfig(t, homeDir))
	if len(endpoints) != 3 {
		t.Fatalf("endpoints = %+v, want three", endpoints)
	}
	if err := runOnboard([]string{"--home", homeDir, "--relay-endpoint", "relay.example.com:443"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	endpoints = storedEndpoints(t, loadStoredConfig(t, homeDir))
	if len(endpoints) != 3 {
		t.Fatalf("equivalent address duplicated endpoint: %+v", endpoints)
	}

	if err := runOnboard([]string{"--home", homeDir, "--no-relay"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range storedEndpoints(t, loadStoredConfig(t, homeDir)) {
		if endpoint.Enabled {
			t.Fatalf("--no-relay left %s enabled", endpoint.ID)
		}
	}
	if err := runOnboard([]string{"--home", homeDir, "--relay"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	enabled := 0
	for _, endpoint := range storedEndpoints(t, loadStoredConfig(t, homeDir)) {
		if endpoint.ID == "relay_official" && endpoint.Enabled {
			enabled++
		}
	}
	if enabled != 1 {
		t.Fatalf("--relay did not enable the official endpoint: %+v", storedEndpoints(t, loadStoredConfig(t, homeDir)))
	}
}

func TestOnboardOfficialRelayNeverRewritesCustomizedOfficialIDEntry(t *testing.T) {
	homeDir := t.TempDir()
	saved, err := store.New(homeDir).SaveDaemonConfigChecked(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id": store.OfficialRelayEndpointID, "label": "My self-hosted relay",
				"address": "relay.example.com:443", "useTls": true, "enabled": false,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = saved
	if err := runOnboard([]string{"--home", homeDir, "--relay"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	endpoints := storedEndpoints(t, loadStoredConfig(t, homeDir))
	if len(endpoints) != 2 {
		t.Fatalf("endpoints = %+v, want customized entry plus hosted official", endpoints)
	}
	customized := endpoints[0]
	if customized.Label != "My self-hosted relay" || customized.Address != "relay.example.com:443" ||
		customized.Enabled {
		t.Fatalf("customized entry was rewritten: %+v", customized)
	}
	hosted := endpoints[1]
	if hosted.Address != store.DefaultRelayAddress || !hosted.UseTLS || !hosted.Enabled ||
		hosted.ID == store.OfficialRelayEndpointID {
		t.Fatalf("hosted official endpoint = %+v, want a fresh id and enabled official address", hosted)
	}

	// Adding the hosted address by flag must also avoid the occupied official id.
	if err := runOnboard([]string{"--home", homeDir, "--relay-endpoint", "wss://app.byspace.cc.cd:443"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	endpoints = storedEndpoints(t, loadStoredConfig(t, homeDir))
	if len(endpoints) != 2 {
		t.Fatalf("equivalent official endpoint duplicated: %+v", endpoints)
	}
	if endpoints[0].Label != "My self-hosted relay" || endpoints[0].Address != "relay.example.com:443" {
		t.Fatalf("customized entry was rewritten by --relay-endpoint: %+v", endpoints[0])
	}

	freshHome := t.TempDir()
	if _, err := store.New(freshHome).SaveDaemonConfigChecked(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id": store.OfficialRelayEndpointID, "label": "Custom",
				"address": "relay.example.com:443", "useTls": true, "enabled": false,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runOnboard([]string{"--home", freshHome, "--relay-endpoint", "wss://app.byspace.cc.cd:443"}, &discardWriter{}); err != nil {
		t.Fatal(err)
	}
	fresh := storedEndpoints(t, loadStoredConfig(t, freshHome))
	if len(fresh) != 2 {
		t.Fatalf("fresh-home endpoints = %+v, want custom plus hosted official", fresh)
	}
	if fresh[0].Label != "Custom" || fresh[0].Address != "relay.example.com:443" {
		t.Fatalf("fresh-home customized entry was rewritten: %+v", fresh[0])
	}
	if fresh[1].Address != store.DefaultRelayAddress || !fresh[1].UseTLS || !fresh[1].Enabled ||
		fresh[1].ID == store.OfficialRelayEndpointID {
		t.Fatalf("fresh-home hosted endpoint = %+v, want fresh id and official address", fresh[1])
	}
}

func loadStoredConfig(t *testing.T, homeDir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(homeDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]any
	if err := json.Unmarshal(data, &disk); err != nil {
		t.Fatal(err)
	}
	return disk
}

func storedEndpoints(t *testing.T, disk map[string]any) []store.RelayEndpoint {
	t.Helper()
	cfg, _ := disk["daemon"].(map[string]any)
	endpoints, err := store.ParseRelayEndpoints(cfg["relayEndpoints"])
	if err != nil {
		t.Fatalf("stored relayEndpoints: %v", err)
	}
	return endpoints
}
