package main_test

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRelaySettingsFromDevice(t *testing.T) {
	f, addr := startPrivate(t)
	owner, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	status := func() record {
		return rpc(t, owner, record{"type": "daemon.get_status.request"}, "daemon.get_status.response")["relay"].(record)
	}
	if s := status(); s["state"] != "off" || s["isDefaultEndpoint"] != true || s["requireProtectedSecurity"] != true {
		t.Fatal(s)
	}
	if info["features"].(record)["relayControls"] != true {
		t.Fatal("device controls unavailable")
	}
	off := rpc(t, owner, record{"type": "daemon.get_pairing_offer.request"}, "daemon.get_pairing_offer.response")
	if off["url"] != "" || off["relayEnabled"] != false {
		t.Fatal("unexpected pairing link")
	}
}

// The configuration tests need a real, isolated address but no live
// data sessions. Use a local HTTP endpoint that declines upgrades.
func unavailableRelay(t *testing.T) string {
	server := httptest.NewServer(nil)
	t.Cleanup(server.Close)
	return server.Listener.Addr().String()
}

func TestRelayChangeAndPairing(t *testing.T) {
	f, addr := startPrivate(t)
	owner, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	change := func(req record) record {
		req["type"] = "daemon.relay.set.request"
		return rpc(t, owner, req, "daemon.relay.set.response")["relay"].(record)
	}
	s := change(record{"endpoint": "ws://" + unavailableRelay(t) + "/ws", "publicEndpoint": "wss://LOCALHOST:4443/"})
	if s["useTls"] != false || s["publicUseTls"] != true || s["publicEndpoint"] != "localhost:4443" || s["isDefaultEndpoint"] != false {
		t.Fatal(s)
	}
	bad := rpc(t, owner, record{"type": "daemon.relay.set.request", "endpoint": "ws://localhost/path"}, "rpc_error")
	if bad["code"] != "invalid_input" {
		t.Fatal(bad)
	}
	rpc(t, owner, record{"type": "set_daemon_config_request", "config": record{"relay": record{"enabled": true}}}, "set_daemon_config_response")
	link := rpc(t, owner, record{"type": "daemon.get_pairing_offer.request"}, "daemon.get_pairing_offer.response")
	_, body, _ := strings.Cut(link["url"].(string), "#offer=")
	raw, err := base64.RawURLEncoding.DecodeString(body)
	var offer record
	if err != nil || json.Unmarshal(raw, &offer) != nil || offer["invite"] != nil || offer["minimumSecurityMode"] != "protected" || offer["serverId"] != info["serverId"] || offer["relay"].(record)["endpoint"] != "localhost:4443" || offer["relay"].(record)["useTls"] != true {
		t.Fatal("invalid offer")
	}
	f.ok("daemon", "config", "set", "daemon.relay.publicEndpoint", "localhost:4040")
	f.ok("daemon", "reload")
	if s := change(record{"publicUseTls": nil}); s["publicEndpoint"] != "localhost:4040" || s["publicUseTls"] != false {
		t.Fatal(s)
	}
	if s := change(record{"enabled": false, "endpoint": nil}); s["isDefaultEndpoint"] != true || s["publicEndpoint"] != s["endpoint"] {
		t.Fatal(s)
	}
}

func TestRelayLaunchLocks(t *testing.T) {
	f := isolated(t)
	f.env = append(f.env, "BYSPACE_LISTEN=127.0.0.1:0", "BYSPACE_RELAY_ENABLED=false", "BYSPACE_RELAY_USE_TLS=true", "BYSPACE_RELAY_PUBLIC_ENDPOINT=localhost:443")
	cmd := f.cmd("daemon", "run")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.cmd("stop").Run(); cmd.Wait() })
	if _, err := bufio.NewReader(out).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	owner, _ := invited(t, f.ok("status")["listen"].(string), f.ok("access", "invite", "--add-device", "owner")["token"])
	s := rpc(t, owner, record{"type": "daemon.get_status.request"}, "daemon.get_status.response")["relay"].(record)
	if s["lockedBySource"] != "BYSPACE_RELAY_ENABLED" || s["endpointLockedBySource"] != "BYSPACE_RELAY_USE_TLS" || s["publicEndpointLockedBySource"] != "BYSPACE_RELAY_PUBLIC_ENDPOINT" {
		t.Fatal(s)
	}
	for _, change := range []record{{"enabled": true}, {"endpoint": "localhost:1"}, {"publicUseTls": false}} {
		change["type"] = "daemon.relay.set.request"
		if e := rpc(t, owner, change, "rpc_error"); e["code"] != "config_locked_by_launch" {
			t.Fatal(e)
		}
	}
}

func TestRelayClientConfiguration(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, owner, record{"type": "daemon.relay.set.request", "endpoint": "ws://127.0.0.1:8888/ws", "publicEndpoint": "https://localhost:9443"}, "daemon.relay.set.response")
	cfg := rpc(t, owner, record{"type": "get_daemon_config_request"}, "get_daemon_config_response")["config"].(record)["relay"].(record)
	if cfg["endpoint"] != "127.0.0.1:8888" || cfg["publicEndpoint"] != "localhost:9443" || cfg["requireProtectedSecurity"] != true {
		t.Fatal(cfg)
	}
}

func TestRelayOwnerInviteLinks(t *testing.T) {
	f, addr := startPrivate(t)
	owner, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, owner, record{"type": "daemon.relay.set.request", "endpoint": unavailableRelay(t), "publicEndpoint": "https://localhost:9443", "enabled": true}, "daemon.relay.set.response")
	invitation := f.ok("access", "invite", "--account", "Visitor")
	links := invitation["links"].(record)
	app, _ := links["app"].(string)
	_, fragment, _ := strings.Cut(app, "#offer=")
	raw, err := base64.RawURLEncoding.DecodeString(fragment)
	var offer record
	if err != nil || json.Unmarshal(raw, &offer) != nil || offer["invite"] != invitation["token"] || offer["serverId"] != info["serverId"] {
		t.Fatal("expected invited pairing URL")
	}
	relay, _ := links["relay"].(string)
	u, err := url.Parse(relay)
	if err != nil || u.Scheme != "relay" || u.Host != "localhost:9443" || u.Query().Get("ssl") != "true" || u.Query().Get("security") != "protected" || u.Query().Get("invite") != invitation["token"] || u.Query().Get("key") != offer["daemonPublicKeyB64"] {
		t.Fatal("expected matching SDK URI")
	}
}
