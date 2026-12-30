package config

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// RelayEndpoint accepts only a relay authority, never arbitrary routes, queries
// or userinfo. A nil TLS preference on a public address inherits the private one.
func RelayEndpoint(raw string) (string, *bool, error) {
	bad := errors.New("invalid_input: Expected a relay host and port or WebSocket URL")
	s := strings.TrimSpace(raw)
	if strings.ContainsAny(s, "?#@%\\<>^|") {
		return "", nil, bad
	}
	scheme, _, has := strings.Cut(s, "://")
	var tls *bool
	if !has {
		s = "ws://" + s
	} else {
		switch strings.ToLower(scheme) {
		case "ws", "http":
			tls = new(bool)
		case "wss", "https":
			tls = new(bool)
			*tls = true
		default:
			return "", nil, bad
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || u.Path != "" && u.Path != "/" && u.Path != "/ws" && u.Path != "/ws/" {
		return "", nil, bad
	}
	host := strings.ToLower(u.Hostname())
	if strings.ContainsAny(u.Host, "[]") || strings.Contains(host, ":") {
		if !strings.HasPrefix(u.Host, "[") || net.ParseIP(host) == nil || !strings.Contains(host, ":") {
			return "", nil, bad
		}
	}
	port := uint64(443)
	if tls != nil && !*tls {
		port = 80
	}
	if u.Port() != "" {
		port, err = strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return "", nil, bad
		}
	}
	if tls == nil && port == 443 {
		tls = new(bool)
		*tls = true
	}
	return net.JoinHostPort(host, strconv.FormatUint(port, 10)), tls, nil
}
