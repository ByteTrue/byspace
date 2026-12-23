package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
)

func TestOfflinePairingOffersUseConfiguredEndpointsAndAppOrigin(t *testing.T) {
	homeDir := t.TempDir()
	writeHomeConfig(t, homeDir, `{
  "version": 1,
  "daemon": {
    "relayEndpoints": [
      {"id":"relay_official","label":"Official relay","address":"app.byspace.cc.cd:443","useTls":true,"enabled":false},
      {"id":"relay_vps","label":"Home VPS","address":"relay.example.com:443","useTls":true,"enabled":true}
    ]
  },
  "app": {"baseUrl": "https://app.byspace.cc.cd"}
}`)

	offers, err := buildOfflinePairingOffers("0.21.0-beta.4", homeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(offers) != 1 {
		t.Fatalf("offers = %+v, want one per enabled endpoint", offers)
	}
	offer := offers[0]
	origin, label, relay := decodeOffer(t, offer.URL)
	if origin != "https://app.byspace.cc.cd" {
		t.Fatalf("app origin = %q, want the configured Web base URL", origin)
	}
	if label != "Home VPS" {
		t.Fatalf("label = %q, want Home VPS", label)
	}
	if relay.Endpoint != "relay.example.com:443" || !relay.UseTLS {
		t.Fatalf("relay = %+v, want the configured endpoint", relay)
	}
}

func TestOfflinePairingOffersFallBackToTheVersionDefaultOrigin(t *testing.T) {
	homeDir := t.TempDir()
	writeHomeConfig(t, homeDir, `{
  "version": 1,
  "daemon": {
    "relayEndpoints": [
      {"id":"relay_vps","label":"Home VPS","address":"relay.example.com:443","useTls":true,"enabled":true}
    ]
  }
}`)
	offers, err := buildOfflinePairingOffers("0.21.0-beta.4", homeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	origin, _, _ := decodeOffer(t, offers[0].URL)
	if origin != "https://app-beta.byspace.cc.cd" {
		t.Fatalf("app origin = %q, want the prerelease default", origin)
	}

	offers, err = buildOfflinePairingOffers("0.21.0", homeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	origin, _, _ = decodeOffer(t, offers[0].URL)
	if origin != "https://app.byspace.cc.cd" {
		t.Fatalf("app origin = %q, want the stable default", origin)
	}
}

func TestOfflinePairingOffersKeepExplicitAppOverride(t *testing.T) {
	homeDir := t.TempDir()
	writeHomeConfig(t, homeDir, `{
  "version": 1,
  "daemon": {
    "relayEndpoints": [
      {"id":"relay_vps","label":"Home VPS","address":"10.0.0.5:8787","useTls":false,"enabled":true}
    ]
  },
  "app": {"baseUrl": "https://app.byspace.cc.cd"}
}`)
	offers, err := buildOfflinePairingOffers("0.21.0-beta.4", homeDir, "https://staging.example")
	if err != nil {
		t.Fatal(err)
	}
	origin, _, relay := decodeOffer(t, offers[0].URL)
	if origin != "https://staging.example" {
		t.Fatalf("app origin = %q, want the explicit override", origin)
	}
	if relay.Endpoint != "10.0.0.5:8787" || relay.UseTLS {
		t.Fatalf("relay = %+v, want the explicit one over plaintext", relay)
	}
}

// Minting offers must not run the daemon's boot path.
func TestOfflinePairingOffersDoNotBootTheHome(t *testing.T) {
	homeDir := t.TempDir()
	writeHomeConfig(t, homeDir, `{
  "version": 1,
  "daemon": {
    "relayEndpoints": [
      {"id":"relay_official","label":"Official relay","address":"app.byspace.cc.cd:443","useTls":true,"enabled":true}
    ]
  }
}`)

	offers, err := buildOfflinePairingOffers("0.21.0", homeDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(offers) != 1 || !strings.Contains(offers[0].URL, "#offer=") {
		t.Fatalf("offers = %+v", offers)
	}
	for _, bootArtifact := range []string{"chief", "cli-credential"} {
		if _, err := os.Stat(filepath.Join(homeDir, bootArtifact)); err == nil {
			t.Fatalf("minting offers created %s, which is a daemon boot side effect", bootArtifact)
		}
	}
}

func TestPairingCommandPrintsOneLinkPerEnabledEndpointAndFilters(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "daemon.get_pairing_offer.request" {
			t.Fatalf("unexpected request %v", req)
		}
		return mockChiefResponse{
			MessageType: "daemon.get_pairing_offer.response",
			Payload: map[string]any{
				"requestId": req["requestId"],
				"offers": []any{
					map[string]any{
						"endpointId": "relay_official", "label": "Official relay",
						"address": "app.byspace.cc.cd:443", "useTls": true,
						"url": "https://app.byspace.cc.cd/#offer=one",
					},
					map[string]any{
						"endpointId": "relay_vps", "label": "Home VPS",
						"address": "relay.example.com:443", "useTls": true,
						"url": "https://app.byspace.cc.cd/#offer=two",
					},
				},
			},
		}
	})

	var out bytes.Buffer
	if err := runPairCmd("0.21.0", []string{"--addr", mock.addr, "--no-qr"}, &out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "Official relay") || !strings.Contains(text, "#offer=one") ||
		!strings.Contains(text, "Home VPS") || !strings.Contains(text, "#offer=two") {
		t.Fatalf("pair output missing offers:\n%s", text)
	}

	out.Reset()
	if err := runPairCmd("0.21.0", []string{"--addr", mock.addr, "--no-qr", "--relay", "home"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "#offer=one") || !strings.Contains(out.String(), "#offer=two") {
		t.Fatalf("label filter output:\n%s", out.String())
	}

	out.Reset()
	if err := runPairCmd("0.21.0", []string{"--addr", mock.addr, "--no-qr", "--relay", "relay.example.com"}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "#offer=one") || !strings.Contains(out.String(), "#offer=two") {
		t.Fatalf("address filter output:\n%s", out.String())
	}

	if err := runPairCmd("0.21.0", []string{"--addr", mock.addr, "--no-qr", "--relay", "missing"}, &out); err == nil {
		t.Fatal("a filter matching no endpoint must fail")
	}
}

func TestPairingCommandRejectsInvalidOfferShapes(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "daemon.get_pairing_offer.response",
			Payload: map[string]any{
				"requestId": req["requestId"],
				"offers": []any{
					map[string]any{
						"endpointId": "relay_vps", "label": "Home VPS",
						"address": "relay.example.com:443", "useTls": "yes",
						"url": "https://app.byspace.cc.cd/#offer=one",
					},
				},
			},
		}
	})

	var out bytes.Buffer
	if err := runPairCmd("0.21.0", []string{"--addr", mock.addr, "--no-qr"}, &out); err == nil {
		t.Fatal("an invalid offers payload must fail explicitly")
	}
}

func TestPairingOfferRefusesToMintForAnotherHomeWhenAddrUnreachable(t *testing.T) {
	_, err := pairingOffers("0.21.0", t.TempDir(), "127.0.0.1:1")
	if err == nil {
		t.Fatal("an unreachable --addr minted an offer instead of failing")
	}
	if !strings.Contains(err.Error(), "different home") {
		t.Fatalf("error does not say the offer would be for another home: %v", err)
	}
}

func writeHomeConfig(t *testing.T, homeDir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(homeDir, "config.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

type offerRelay struct {
	Endpoint string `json:"endpoint"`
	UseTLS   bool   `json:"useTls"`
}

func decodeOffer(t *testing.T, offer string) (string, string, offerRelay) {
	t.Helper()
	marker := "#offer="
	idx := strings.Index(offer, marker)
	if idx < 0 {
		t.Fatalf("offer %q carries no fragment", offer)
	}
	raw := offer[idx+len(marker):]
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("offer fragment is not base64url: %v", err)
	}
	var payload struct {
		Label string     `json:"label"`
		Relay offerRelay `json:"relay"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		t.Fatalf("offer payload is not JSON: %v", err)
	}
	u, err := url.Parse(offer[:idx])
	if err != nil {
		t.Fatalf("offer origin is not a URL: %v", err)
	}
	return u.Scheme + "://" + u.Host, payload.Label, payload.Relay
}

func TestPairingQRCodeIsRenderedNotOptIn(t *testing.T) {
	offer := "https://app.example.test/#offer=abc"
	qr, reason := renderPairingQRCode(offer, io.Discard)
	if qr != "" {
		t.Fatalf("a QR code was rendered to a non-terminal")
	}
	if reason != "" {
		t.Fatalf("a non-terminal got an explanation it cannot need: %q", reason)
	}
	code, err := server.RenderASCIIQRCode(offer)
	if err != nil {
		t.Fatalf("RenderASCIIQRCode: %v", err)
	}
	if strings.Count(code, "\n") < 5 {
		t.Fatalf("the QR rendering is %d lines, which cannot be a symbol", strings.Count(code, "\n")+1)
	}
	if widest := widestLine(code); widest < 20 {
		t.Fatalf("the QR rendering is %d columns wide", widest)
	}
}
