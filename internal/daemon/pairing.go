package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"

	"github.com/ByteTrue/byspace/internal/config"
)

// Release builds set these alongside EXPO_PUBLIC_BYSPACE_RELAY_ENDPOINT and
// EXPO_PUBLIC_BYSPACE_WEB_URL via -ldflags -X. No upstream service fallback.
var defaultRelayEndpoint, publicWebURL string

type relayControl struct {
	link   *relayLink
	ctx    context.Context
	key    []byte
	listen string
	live   *config.Live
}
type relaySettings struct {
	enabled, tls, publicTLS, hosted bool
	endpoint, public                string
}

func relaySettingsFor(l *config.Live) (relaySettings, error) {
	var s relaySettings
	s.enabled = l.Settings()["relayEnabled"].(bool)
	addr, ok := l.Value("daemon.relay.endpoint")
	s.hosted = !ok
	if !ok {
		addr = defaultRelayEndpoint
	}
	s.tls = true
	if addr != "" {
		raw, _ := addr.(string)
		endpoint, tls, err := config.RelayEndpoint(raw)
		if err != nil {
			return s, err
		}
		s.endpoint = endpoint
		s.tls = tls != nil && *tls
		if s.hosted {
			s.tls = true
		}
	}
	if v, ok := l.Value("daemon.relay.useTls"); ok {
		s.tls = v == true
	}
	s.public, s.publicTLS = s.endpoint, s.tls
	if addr, ok := l.Value("daemon.relay.publicEndpoint"); ok {
		raw, _ := addr.(string)
		endpoint, tls, err := config.RelayEndpoint(raw)
		if err != nil {
			return s, err
		}
		s.public = endpoint
		if tls != nil {
			s.publicTLS = *tls
		}
	}
	if v, ok := l.Value("daemon.relay.publicUseTls"); ok {
		s.publicTLS = v == true
	}
	return s, nil
}

func (r *relayControl) locks() map[string]string {
	locks := map[string]string{}
	for _, item := range []struct{ field, key, name string }{
		{"lockedBy", "enabled", "ENABLED"},
		{"endpointLockedBy", "endpoint", "ENDPOINT"},
		{"endpointLockedBy", "useTls", "USE_TLS"},
		{"publicEndpointLockedBy", "publicEndpoint", "PUBLIC_ENDPOINT"},
		{"publicEndpointLockedBy", "publicUseTls", "PUBLIC_USE_TLS"},
	} {
		if _, ok := r.live.Overrides["daemon.relay."+item.key]; ok && locks[item.field] == "" {
			locks[item.field] = "BYSPACE_RELAY_" + item.name
		}
	}
	return locks
}

func (a *access) relayStatus(p *peer) result {
	r := &a.relay
	s, err := relaySettingsFor(r.live)
	state := "off"
	var last any
	if s.enabled {
		state = "connecting"
		if err != nil || s.endpoint == "" {
			state = "error"
			last = "BySpace relay endpoint is not configured"
		}
	}
	if r.link != nil {
		state = r.link.state
		last = r.link.last
	}
	out := result{"enabled": s.enabled, "endpoint": s.endpoint, "publicEndpoint": s.public, "useTls": s.tls, "publicUseTls": s.publicTLS, "isDefaultEndpoint": s.hosted, "requireProtectedSecurity": true, "state": state, "lastError": last, "connectedClientCount": a.relayCount(), "disconnectsCurrentConnection": p.ws.link != nil && p.ws.link == r.link}
	for key, source := range r.locks() {
		out[key] = "launch"
		out[key+"Source"] = source
	}
	return out
}

func (a *access) pairingOffer(invite string) (result, error) {
	s, err := relaySettingsFor(a.relay.live)
	if err != nil {
		return nil, err
	}
	if !s.enabled {
		return result{"relayEnabled": false, "url": "", "qr": nil}, nil
	}
	if s.endpoint == "" || s.public == "" {
		return nil, errors.New("invalid_input: Configure a BySpace relay first")
	}
	offer := result{"v": 2, "serverId": a.serverID, "daemonPublicKeyB64": a.publicKey, "relay": result{"endpoint": s.public, "useTls": s.publicTLS}, "minimumSecurityMode": "protected"}
	if invite != "" {
		offer["invite"] = invite
	}
	raw, err := json.Marshal(offer)
	if err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(publicWebURL, "/")
	if base == "" {
		base = "byspace://pair"
	}
	out := result{"relayEnabled": true, "url": base + "/#offer=" + base64.RawURLEncoding.EncodeToString(raw), "qr": nil}
	if invite != "" {
		q := url.Values{"key": {a.publicKey}, "security": {"protected"}, "invite": {invite}}
		if s.publicTLS {
			q.Set("ssl", "true")
		}
		uri := url.URL{Scheme: "relay", Host: s.public, Path: "/" + a.serverID, RawQuery: q.Encode()}
		out["relay"] = uri.String()
	}
	return out, nil
}

type relayChange struct {
	Enabled, UseTLS                        *bool
	Endpoint, PublicEndpoint, PublicUseTLS json.RawMessage
	Confirmed                              bool
	Config                                 result
}

func (c relayChange) apply(d config.Document) error {
	set := func(name string, v any) { d.Set("daemon.relay."+name, v, v == nil) }
	if c.Enabled != nil {
		set("enabled", *c.Enabled)
	}
	for _, field := range []struct {
		key, tls string
		raw      json.RawMessage
	}{{"endpoint", "useTls", c.Endpoint}, {"publicEndpoint", "publicUseTls", c.PublicEndpoint}} {
		if field.raw == nil {
			continue
		}
		var raw *string
		if json.Unmarshal(field.raw, &raw) != nil {
			return invalid
		}
		if raw == nil {
			set(field.key, nil)
			set(field.tls, nil)
			if field.key == "endpoint" {
				set("publicEndpoint", nil)
				set("publicUseTls", nil)
			}
			continue
		}
		addr, tls, err := config.RelayEndpoint(*raw)
		if err != nil {
			return err
		}
		set(field.key, addr)
		if tls != nil {
			set(field.tls, *tls)
		} else if field.key == "endpoint" {
			set(field.tls, false)
		} else {
			set(field.tls, nil)
		}
	}
	if c.UseTLS != nil {
		set("useTls", *c.UseTLS)
	}
	if c.PublicUseTLS != nil {
		var b *bool
		if json.Unmarshal(c.PublicUseTLS, &b) != nil {
			return invalid
		}
		if b == nil {
			set("publicUseTls", nil)
		} else {
			set("publicUseTls", *b)
		}
	}
	return nil
}

func (a *access) changeRelay(p *peer, c relayChange, patch bool) (result, error) {
	if patch && len(c.Config) == 1 {
		if enabled, ok := c.Config["autoArchiveAfterMerge"].(bool); ok {
			if p.account != "owner" {
				return nil, denied
			}
			if err := config.Edit(a.home, func(doc config.Document) error { return doc.Set("daemon.autoArchiveAfterMerge", enabled, false) }); err != nil {
				return nil, err
			}
			live := a.relay.live
			doc := maps.Clone(live.Current)
			child := maps.Clone(object(doc["daemon"]))
			if child == nil {
				child = result{}
			}
			child["autoArchiveAfterMerge"] = enabled
			doc["daemon"] = child
			live.Current = doc
			a.settings(live.ClientSettings())
			return result{"config": a.clientSettings}, nil
		}
	}
	if patch {
		relay, _ := c.Config["relay"].(map[string]any)
		enabled, ok := relay["enabled"].(bool)
		if len(c.Config) != 1 || len(relay) != 1 || !ok {
			return nil, invalid
		}
		c = relayChange{Enabled: &enabled}
	}
	for key, source := range a.relay.locks() {
		if key == "lockedBy" && c.Enabled != nil || key == "endpointLockedBy" && (c.Endpoint != nil || c.UseTLS != nil) || key == "publicEndpointLockedBy" && (c.PublicEndpoint != nil || c.PublicUseTLS != nil || string(c.Endpoint) == "null") {
			return nil, fmt.Errorf("config_locked_by_launch: Relay setting is set by %s. Remove it and restart the daemon to change it here.", source)
		}
	}
	l := a.relay.live
	var saved any
	confirmation := errors.New("confirmation required")
	count := 0
	err := config.Edit(a.home, func(d config.Document) error {
		if err := c.apply(d); err != nil {
			return err
		}
		next := *l
		next.Current = d
		s, err := relaySettingsFor(&next)
		if err != nil {
			return err
		}
		if s.enabled && s.endpoint == "" {
			return fmt.Errorf("invalid_input: Configure a BySpace relay first")
		}
		if !a.relay.link.serves(s) {
			count = a.relayCount()
			if count > 0 && !c.Confirmed {
				return confirmation
			}
		}
		saved, _ = d.Get("daemon.relay")
		return nil
	})
	if err == confirmation {
		if patch {
			return nil, errors.New("confirmation_required: Confirm disconnecting relay clients")
		}
		return result{"confirmationRequired": true, "disconnectedSessionCount": 0, "relay": a.relayStatus(p)}, nil
	}
	if err != nil {
		return nil, err
	}
	// Do not mutate Startup or apply unrelated changes pending a reload.
	doc := maps.Clone(l.Current)
	old, _ := doc["daemon"].(result)
	daemon := maps.Clone(old)
	if daemon == nil {
		daemon = result{}
	}
	doc["daemon"] = daemon
	daemon["relay"] = saved
	l.Current = doc
	a.applyRelay(p)
	a.settings(l.ClientSettings())
	if patch {
		return result{"config": a.clientSettings}, nil
	}
	return result{"confirmationRequired": false, "disconnectedSessionCount": count, "relay": a.relayStatus(p)}, nil
}
