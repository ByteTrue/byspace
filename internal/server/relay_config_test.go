package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestResolveRelayEndpointsDefaultsToOfficialDisabled(t *testing.T) {
	endpoints, err := ResolveRelayEndpoints(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoints) != 1 || endpoints[0].ID != store.OfficialRelayEndpointID {
		t.Fatalf("default endpoints = %+v", endpoints)
	}
	if endpoints[0].Enabled {
		t.Fatal("official relay must start disabled")
	}
}

func TestResolveRelayEndpointsReadsNormalizedList(t *testing.T) {
	endpoints, err := ResolveRelayEndpoints(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id": "relay_a", "label": "Home", "address": "wss://Relay.Example.com",
				"useTls": true, "enabled": true,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoints) != 1 || endpoints[0].Address != "relay.example.com:443" || !endpoints[0].Enabled {
		t.Fatalf("endpoints = %+v", endpoints)
	}
}

func TestInvalidRelayOverrideReturnsAnError(t *testing.T) {
	srv := &Server{store: store.New(t.TempDir()), relayOverride: "not a host"}
	if _, err := srv.effectiveRelayEndpoints(); err == nil {
		t.Fatal("invalid relay override must fail explicitly")
	}
}
