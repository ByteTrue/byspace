package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOfficialRelayEndpointIsTheDefaultEntry(t *testing.T) {
	endpoints, err := RelayEndpointsFromConfig(New(t.TempDir()).LoadDaemonConfig())
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoints) != 1 {
		t.Fatalf("default relay endpoints = %+v, want the official entry", endpoints)
	}
	official := endpoints[0]
	if official.ID != OfficialRelayEndpointID || official.Label != OfficialRelayLabel {
		t.Fatalf("official identity = %+v", official)
	}
	if official.Address != DefaultRelayAddress || !official.UseTLS {
		t.Fatalf("official address = %q tls=%v, want %s over TLS", official.Address, official.UseTLS, DefaultRelayAddress)
	}
	if official.Enabled {
		t.Fatal("the official relay starts disabled until the user enables it")
	}
}

func TestRelayEndpointValidationRejectsInvalidAndDuplicateAddresses(t *testing.T) {
	valid := map[string]any{
		"id":      "relay_one",
		"label":   "Home relay",
		"address": "wss://Relay.Example.com",
		"useTls":  true,
		"enabled": true,
	}
	if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": []any{valid}}); err != nil {
		t.Fatalf("valid endpoint rejected: %v", err)
	}

	for _, badAddress := range []string{
		"",
		"   ",
		"ws://",
		"ftp://relay.example.com",
		"relay.example.com:0",
		"relay.example.com:70000",
		"relay.example.com:notaport",
		"http://user:pass@relay.example.com",
		"::1",
	} {
		bad := map[string]any{
			"id":      "relay_bad",
			"label":   "Bad",
			"address": badAddress,
			"enabled": true,
		}
		if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": []any{bad}}); err == nil {
			t.Fatalf("address %q was accepted", badAddress)
		}
	}

	duplicate := []any{
		map[string]any{"id": "relay_a", "label": "A", "address": "relay.example.com:443", "useTls": true, "enabled": true},
		map[string]any{"id": "relay_b", "label": "B", "address": "wss://RELAY.example.com", "useTls": true, "enabled": false},
	}
	if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": duplicate}); err == nil {
		t.Fatal("equivalent normalized addresses must be rejected as duplicates")
	}
}

func TestRequiringLabelAndStableIdentity(t *testing.T) {
	cases := []map[string]any{
		{"id": "", "label": "A", "address": "relay.example.com:443"},
		{"id": "relay_a", "label": "   ", "address": "relay.example.com:443"},
		{"label": "A", "address": "relay.example.com:443"},
	}
	for _, entry := range cases {
		if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": []any{entry}}); err == nil {
			t.Fatalf("invalid entry %+v accepted", entry)
		}
	}
}

func TestSavingRelayEndpointsNormalizesAndAllowsAnEmptyList(t *testing.T) {
	s := New(t.TempDir())
	_, err := s.SaveDaemonConfigChecked(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id":              "relay_vps",
				"label":           " VPS ",
				"address":         "WSS://Relay.Example.com/ws",
				"useTls":          false,
				"internalAddress": "ws://10.0.0.5:8787",
				"enabled":         true,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	endpoints, err := RelayEndpointsFromConfig(s.LoadDaemonConfig())
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoints) != 1 {
		t.Fatalf("saved endpoints = %+v", endpoints)
	}
	got := endpoints[0]
	if got.Label != "VPS" {
		t.Fatalf("label = %q, want trimmed", got.Label)
	}
	if got.Address != "relay.example.com:443" || !got.UseTLS {
		t.Fatalf("address = %q tls=%v, want normalized TLS endpoint", got.Address, got.UseTLS)
	}
	if got.Internal == nil || got.Internal.Address != "10.0.0.5:8787" {
		t.Fatalf("internal target = %+v, want normalized address", got.Internal)
	}
	if got.Internal.UseTLS {
		t.Fatalf("internal TLS = %v, want plaintext", got.Internal.UseTLS)
	}

	// Removing every endpoint must stay removed instead of re-populating the official entry.
	if _, err := s.SaveDaemonConfigChecked(map[string]any{"relayEndpoints": []any{}}); err != nil {
		t.Fatal(err)
	}
	if endpoints, err := RelayEndpointsFromConfig(s.LoadDaemonConfig()); err != nil || len(endpoints) != 0 {
		t.Fatalf("empty list loaded as %+v (err %v)", endpoints, err)
	}
}

func TestMalformedRelayEndpointsInConfigReturnAnError(t *testing.T) {
	if _, err := RelayEndpointsFromConfig(map[string]any{"relayEndpoints": "nope"}); err == nil {
		t.Fatal("malformed relayEndpoints must be an error, not an empty list")
	}
}

func TestRelayEndpointValidationRejectsInternalTLSSwitchWithoutAddress(t *testing.T) {
	entry := map[string]any{
		"id": "relay_internal", "label": "Internal",
		"address": "relay.example.com:443", "useTls": true,
		"internalUseTls": false, "enabled": true,
	}
	if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": []any{entry}}); err == nil {
		t.Fatal("internalUseTls without internalAddress must be rejected")
	}
	entry["internalAddress"] = nil
	if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": []any{entry}}); err == nil {
		t.Fatal("internalUseTls with null internalAddress must be rejected")
	}
	entry["internalAddress"] = "   "
	if err := ValidateDaemonConfig(map[string]any{"relayEndpoints": []any{entry}}); err == nil {
		t.Fatal("internalUseTls with an empty internalAddress must be rejected")
	}
}

func TestSavingAppBaseUrlRejectsWrongType(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.SaveDaemonConfigChecked(map[string]any{
		"app": map[string]any{"baseUrl": 42},
	}); err == nil {
		t.Fatal("a non-string app.baseUrl must fail explicitly")
	}
}

func TestSavingInvalidRelayEndpointsFails(t *testing.T) {
	s := New(t.TempDir())
	if _, err := s.SaveDaemonConfigChecked(map[string]any{
		"relayEndpoints": []any{
			map[string]any{"id": "relay_a", "label": "A", "address": "not a host"},
		},
	}); err == nil {
		t.Fatal("invalid endpoint was persisted")
	}
}

func TestSavingConfigRemovesOldSingleRelayAndFlatAppBaseUrlKeys(t *testing.T) {
	homeDir := t.TempDir()
	disk := map[string]any{
		"version":    1,
		"appBaseUrl": "https://legacy.example",
		"daemon": map[string]any{
			"relay":      map[string]any{"enabled": true, "endpoint": "legacy.example:443"},
			"appBaseUrl": "https://legacy-daemon.example",
			"app":        map[string]any{"baseUrl": "https://legacy-app.example"},
		},
	}
	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(homeDir)
	cur, err := s.SaveDaemonConfigChecked(map[string]any{"autoArchiveAfterMerge": true})
	if err != nil {
		t.Fatal(err)
	}
	for _, stale := range []string{"relay", "appBaseUrl"} {
		if _, present := cur[stale]; present {
			t.Fatalf("returned config kept old key %q: %+v", stale, cur)
		}
	}
	var saved map[string]any
	data, err := os.ReadFile(filepath.Join(homeDir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if _, present := saved["appBaseUrl"]; present {
		t.Fatalf("disk kept flat appBaseUrl: %+v", saved)
	}
	daemon, _ := saved["daemon"].(map[string]any)
	for _, stale := range []string{"relay", "appBaseUrl", "app"} {
		if _, present := daemon[stale]; present {
			t.Fatalf("disk kept daemon.%s: %+v", stale, daemon)
		}
	}
}
