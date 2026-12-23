package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestResolveRelayEndpointsDefaultsToOfficialDisabled(t *testing.T) {
	endpoints := ResolveRelayEndpoints(map[string]any{})
	if len(endpoints) != 1 || endpoints[0].ID != store.OfficialRelayEndpointID {
		t.Fatalf("default endpoints = %+v", endpoints)
	}
	if endpoints[0].Enabled {
		t.Fatal("official relay must start disabled")
	}
}

func TestResolveRelayEndpointsReadsNormalizedList(t *testing.T) {
	endpoints := ResolveRelayEndpoints(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id": "relay_a", "label": "Home", "address": "wss://Relay.Example.com",
				"useTls": true, "enabled": true,
			},
		},
	})
	if len(endpoints) != 1 || endpoints[0].Address != "relay.example.com:443" || !endpoints[0].Enabled {
		t.Fatalf("endpoints = %+v", endpoints)
	}
}
