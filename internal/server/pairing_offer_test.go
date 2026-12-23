package server

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildPairingOfferUsesTheChannelAppOrigin(t *testing.T) {
	cases := []struct {
		name     string
		version  string
		endpoint string
		appBase  string
		want     string
	}{
		{"beta build", "0.21.0-beta.1", "relay.byspace.cc.cd:443", "", "https://app-beta.byspace.cc.cd/#offer="},
		{"stable build", "0.21.0", "relay.byspace.cc.cd:443", "", "https://app.byspace.cc.cd/#offer="},
		{"explicit app base wins", "0.21.0-beta.1", "relay.example.com:443", "https://custom.example", "https://custom.example/#offer="},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{serverID: "srv_x", pubKeyB64: "pk", version: c.version}
			got, err := s.BuildPairingOfferURL(PairingOfferTarget{
				RelayEndpoint: c.endpoint, UseTLS: true, AppBaseURL: c.appBase, Label: "Home relay",
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got, c.want) {
				t.Fatalf("got %s, want prefix %s", got, c.want)
			}
		})
	}
}

func TestBuildPairingOfferNormalizesAndCarriesTheRelayLabel(t *testing.T) {
	got, err := BuildPairingOfferURLForHome(PairingOfferIdentity{ServerID: "srv_x", PublicKeyB64: "pk", Version: "0.21.0"}, PairingOfferTarget{
		RelayEndpoint: "WSS://Relay.Example.com/ws", UseTLS: false, AppBaseURL: "", Label: "Home relay",
	})
	if err != nil {
		t.Fatal(err)
	}
	marker := "#offer="
	idx := strings.Index(got, marker)
	if idx < 0 {
		t.Fatalf("offer %q carries no fragment", got)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(got[idx+len(marker):])
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Label string `json:"label"`
		Relay struct {
			Endpoint string `json:"endpoint"`
			UseTLS   bool   `json:"useTls"`
		} `json:"relay"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Label != "Home relay" {
		t.Fatalf("label = %q, want Home relay", payload.Label)
	}
	if payload.Relay.Endpoint != "relay.example.com:443" || !payload.Relay.UseTLS {
		t.Fatalf("relay = %+v, want normalized TLS endpoint", payload.Relay)
	}

	if _, err := BuildPairingOfferURLForHome(PairingOfferIdentity{ServerID: "srv_x", PublicKeyB64: "pk", Version: "0.21.0"}, PairingOfferTarget{}); err == nil {
		t.Fatal("empty endpoint must fail explicitly")
	}
	if _, err := BuildPairingOfferURLForHome(PairingOfferIdentity{ServerID: "srv_x", PublicKeyB64: "pk", Version: "0.21.0"}, PairingOfferTarget{RelayEndpoint: "not a host"}); err == nil {
		t.Fatal("invalid endpoint must fail explicitly")
	}
}

func TestStoredAppBaseURLReadsOnlyCanonicalAppBaseUrl(t *testing.T) {
	if got := StoredAppBaseURL(map[string]any{"appBaseUrl": "https://legacy.example"}); got != "" {
		t.Fatalf("legacy flat appBaseUrl was read as %q", got)
	}
	if got := StoredAppBaseURL(map[string]any{"app": map[string]any{"baseUrl": "https://canonical.example/"}}); got != "https://canonical.example/" {
		t.Fatalf("canonical app.baseUrl = %q", got)
	}
}
