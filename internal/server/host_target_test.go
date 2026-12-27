package server

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func offerURLForTest(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return "https://app.byspace.cc.cd/#offer=" + base64.RawURLEncoding.EncodeToString(raw)
}

func TestParseHostTargetDescriptionsAndCredentials(t *testing.T) {
	const (
		routeID = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
		secret  = "example-secret"
	)
	cases := []struct {
		name        string
		input       string
		description string
		kind        string
	}{
		{"bare host", "127.0.0.1:6777", "tcp://127.0.0.1:6777", "socket"},
		{"bare port", "4321", "tcp://127.0.0.1:4321", "socket"},
		{"ipv6", "[::1]:4321", "tcp://[::1]:4321", "socket"},
		{"tcp", "tcp://example.com:6767?password=" + secret + "&invite=inv_secret", "tcp://example.com:6767", "socket"},
		{"ws", "wss://example.com/custom?password=" + secret, "wss://example.com", "socket"},
		{"unix", "unix:///tmp/byspace.sock", "unix:///tmp/byspace.sock", "unix"},
		{"pipe", `pipe://\\.\pipe\byspace`, `pipe://\\.\pipe\byspace`, "pipe"},
		{"raw pipe", `\\.\pipe\byspace`, `pipe://\\.\pipe\byspace`, "pipe"},
		{"ssh defaults", "ssh://deploy@build-box", "ssh://build-box (daemon port 6777)", "ssh"},
		{"ssh ports", "ssh://deploy@build-box:2222?daemonPort=7777&password=" + secret, "ssh://build-box:2222 (daemon port 7777)", "ssh"},
		{"ssh ipv6", "ssh://deploy@[2001:db8::1]:2222", "ssh://[2001:db8::1]:2222 (daemon port 6777)", "ssh"},
		{"relay v2", "relay://relay.example.com:443/srv_host?key=pk_test&ssl=true&security=protected&label=Home+VPS&invite=inv_secret", "relay://relay.example.com:443/srv_host", "relay"},
		{"relay v3", "relay://relay.example.com:443/srv_host?key=pk_test&route=" + routeID + "&ssl=true&security=protected", "relay://relay.example.com:443/srv_host", "relay"},
		{"offer v2", offerURLForTest(t, map[string]any{
			"v": 2, "serverId": "srv_host", "daemonPublicKeyB64": "pk_test",
			"relay":               map[string]any{"endpoint": "relay.example.com:443", "useTls": true},
			"minimumSecurityMode": "protected",
			"label":               "Home VPS",
		}), "relay://relay.example.com:443/srv_host", "relay"},
		{"offer v3", offerURLForTest(t, map[string]any{
			"v": 3, "serverId": "srv_host", "daemonPublicKeyB64": "pk_test",
			"relay":               map[string]any{"endpoint": "relay.example.com:443", "useTls": true, "routeId": routeID},
			"minimumSecurityMode": "protected",
			"invite":              "inv_secret",
		}), "relay://relay.example.com:443/srv_host", "relay"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, err := parseHostTarget(tc.input)
			if err != nil {
				t.Fatalf("parseHostTarget(%q): %v", tc.input, err)
			}
			if target.kind != tc.kind || target.description != tc.description {
				t.Fatalf("target = %+v, want kind %q description %q", target, tc.kind, tc.description)
			}
			if strings.Contains(target.description, secret) {
				t.Fatalf("description leaked secret: %q", target.description)
			}
		})
	}
}

func TestParseHostTargetSSHPreservesUsernameAndPorts(t *testing.T) {
	target, err := parseHostTarget("ssh://deploy@my_ssh-alias:2222?daemonPort=7777&password=secret")
	if err != nil {
		t.Fatal(err)
	}
	if target.sshHost != "deploy@my_ssh-alias" || target.sshPort != "2222" || target.daemonPort != "7777" || target.password != "secret" {
		t.Fatalf("ssh target = %+v", target)
	}
	if target.description != "ssh://my_ssh-alias:2222 (daemon port 7777)" {
		t.Fatalf("description = %q", target.description)
	}
	encoded, err := parseHostTarget("ssh://alice%3Aexample-secret@my-alias")
	if err != nil {
		t.Fatal(err)
	}
	if encoded.sshHost != "alice:example-secret@my-alias" {
		t.Fatalf("encoded username host = %q", encoded.sshHost)
	}
	if strings.Contains(encoded.description, "example-secret") || encoded.description != "ssh://my-alias (daemon port 6777)" {
		t.Fatalf("encoded username description = %q", encoded.description)
	}
	ipv6, err := parseHostTarget("ssh://deploy@[2001:db8::1]:2222")
	if err != nil {
		t.Fatal(err)
	}
	if ipv6.sshHost != "deploy@2001:db8::1" || ipv6.sshPort != "2222" || ipv6.daemonPort != "6777" {
		t.Fatalf("ipv6 ssh target = %+v", ipv6)
	}
}

func TestParseHostTargetRelayV3AndSecurity(t *testing.T) {
	const routeID = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
	uri, err := parseHostTarget("relay://relay.example.com:443/srv_host?key=pk_test&route=" + routeID + "&ssl=true&security=protected&label=Home+VPS")
	if err != nil {
		t.Fatal(err)
	}
	if uri.relay == nil || uri.relay.Version != 3 || uri.relay.RouteID != routeID ||
		uri.relay.MinimumSecurityMode != "protected" || !uri.relay.UseTLS || uri.relay.ServerID != "srv_host" ||
		uri.relay.Label != "Home VPS" {
		t.Fatalf("relay uri offer = %+v", uri.relay)
	}
	if uri.description != "relay://relay.example.com:443/srv_host" || strings.Contains(uri.description, routeID) {
		t.Fatalf("relay description = %q", uri.description)
	}
	if got := buildHostRelayURL(uri); !strings.Contains(got, "serverId="+routeID) {
		t.Fatalf("relay dial URL = %q, want routeId serverId", got)
	}

	offer, err := parseHostTarget(offerURLForTest(t, map[string]any{
		"v": 3, "serverId": "srv_host", "daemonPublicKeyB64": "pk_test",
		"relay":               map[string]any{"endpoint": "relay.example.com:443", "useTls": true, "routeId": routeID},
		"minimumSecurityMode": "protected",
		"label":               "Home VPS",
		"invite":              "inv_secret",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if offer.relay == nil || offer.relay.Version != 3 || offer.relay.RouteID != routeID ||
		offer.relay.MinimumSecurityMode != "protected" || offer.relay.Label != "Home VPS" ||
		offer.relay.Invite != "inv_secret" || offer.invite != "inv_secret" {
		t.Fatalf("offer v3 = %+v relay=%+v", offer, offer.relay)
	}
}

func TestParseHostTargetRejectsMalformedAndDuplicateInputsWithoutLeaking(t *testing.T) {
	const (
		routeID = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
		secret  = "example-secret"
	)
	tcpOffer := func(payload map[string]any) string { return offerURLForTest(t, payload) }
	bad := []string{
		"",
		"unix://",
		"ssh://-bad",
		"ssh://user:" + secret + "@host",
		"ssh://host?unknown=" + secret,
		"ssh://host?daemonPort=7777&daemonPort=7778",
		"ssh://host?daemonPort=0",
		"ssh://host?daemonPort=70000",
		"ssh://host:0",
		"ssh://host:70000",
		"ssh://host/path",
		"ssh://host?password=a&password=b",
		"ssh://host#fragment",
		"tcp://host:0",
		"tcp://host:70000",
		"tcp://host:6767/path",
		"tcp://host:6767#fragment",
		"tcp://host:6767?invite=a&invite=b",
		"tcp://host:6767?password=a&password=b",
		"tcp://host:6767?unknown=" + secret,
		"ws://host:6767/ws?token=" + secret,
		"relay://relay.example.com:443/srv?key=pk&unknown=" + secret,
		"tcp://user:" + secret + "@host:6767",
		"tcp://0.0.0.0:6767",
		"tcp://[::]:6767",
		"0.0.0.0:6767",
		"ws://0.0.0.0:6767/ws",
		"ws://[::]:6767/ws",
		"relay://0.0.0.0:443/srv?key=pk",
		"ssh://0.0.0.0",
		"ssh://[::]",
		"ws://user:" + secret + "@host:6767/ws",
		"ws://host:6767/ws?password=a&password=b",
		"ws://host:70000/ws",
		"relay://user:" + secret + "@relay.example.com:443/srv?key=pk",
		"relay://relay.example.com:443/srv?key=pk&route=" + routeID + "&route=" + routeID,
		"relay://relay.example.com:443/srv?key=pk&route=rt-bad",
		"relay://relay.example.com:443/srv?key=pk&security=legacy",
		"relay://relay.example.com:443/srv?key=pk&invite=a&invite=b",
		"relay://relay.example.com:443/srv?key=pk&label=a&label=b",
		"relay://relay.example.com:443/srv?key=pk&key=other",
		"relay://relay.example.com:443/srv",
		"relay://alice:" + secret + "@localhost:6767/server?key=private",
		"tcp://localhost/path:6767",
		"alice:" + secret + "@localhost:6767",
		"not-a-scheme://localhost:6767",
		"localhost/path:6767",
		"localhost?password=" + secret + ":6767",
		"localhost#" + secret + ":6767",
		`C:\Users\socket`,
		"https://app.example/#offer=",
		"https://app.example/#offer=%%%",
		tcpOffer(map[string]any{"v": 1, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}}),
		tcpOffer(map[string]any{"v": 4, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}}),
		tcpOffer(map[string]any{"v": 2, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}, "minimumSecurityMode": "legacy"}),
		tcpOffer(map[string]any{"v": 2, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}, "minimumSecurityMode": 1}),
		tcpOffer(map[string]any{"v": 3, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443", "routeId": "rt-bad"}}),
		tcpOffer(map[string]any{"v": 3, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}}),
		tcpOffer(map[string]any{"v": 3, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "alice:" + secret + "@localhost:6767", "routeId": routeID}}),
		tcpOffer(map[string]any{"v": 2, "serverId": "", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}}),
		tcpOffer(map[string]any{"v": 2, "serverId": "srv", "daemonPublicKeyB64": "", "relay": map[string]any{"endpoint": "relay.example.com:443"}}),
		tcpOffer(map[string]any{"v": 2, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443", "useTls": "yes"}}),
		tcpOffer(map[string]any{"v": 2, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "localhost/path:6767"}}),
		tcpOffer(map[string]any{"v": 2, "serverId": "srv", "daemonPublicKeyB64": "pk", "relay": map[string]any{"endpoint": "relay.example.com:443"}, "invite": ""}),
	}
	for _, input := range bad {
		target, err := parseHostTarget(input)
		if err == nil {
			t.Fatalf("parseHostTarget(%q) = %+v, want invalid", input, target)
		}
		hostErr, ok := err.(*hostError)
		if !ok || hostErr.code != "invalid_connection" {
			t.Fatalf("parseHostTarget(%q) error = %#v, want invalid_connection", input, err)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "private") {
			t.Fatalf("parseHostTarget(%q) leaked secret in error %q", input, err.Error())
		}
	}
}
