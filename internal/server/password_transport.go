package server

import (
	"errors"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

// Only password retry pacing uses this policy. The socket peer remains
// authoritative for transport details and owner IPC is established by the OS.
type passwordProxyPolicy []netip.Prefix

func configuredPasswordProxies(config map[string]any) any {
	raw, configured := config["trustedProxies"]
	if env := strings.TrimSpace(os.Getenv("BYSPACE_TRUSTED_PROXIES")); env != "" {
		switch strings.ToLower(env) {
		case "1", "true", "yes", "on":
			raw = true
		case "0", "false", "no", "off":
			return []any{}
		default:
			var values []any
			for _, part := range strings.Split(env, ",") {
				values = append(values, strings.TrimSpace(part))
			}
			raw = values
		}
	} else if !configured {
		raw = []any{"loopback"}
	}
	return raw
}

func passwordProxies(config map[string]any) passwordProxyPolicy {
	// Startup retains the existing direct-only fallback. Reload is checked separately.
	policy, _ := parsePasswordProxies(configuredPasswordProxies(config))
	return policy
}

var errTrustedProxies = errors.New("daemon.trustedProxies requires true or a list of IP addresses, CIDR ranges or supported network names")

func parsePasswordProxies(raw any) (passwordProxyPolicy, error) {
	if raw == true {
		return passwordProxyPolicy{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}, nil
	}
	values, ok := raw.([]any)
	if !ok {
		return nil, errTrustedProxies
	}
	var policy passwordProxyPolicy
	for _, value := range values {
		text, _ := value.(string)
		text = strings.TrimSpace(text)
		switch text {
		case "loopback":
			policy = append(policy, netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"))
		case "linklocal":
			policy = append(policy, netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fe80::/10"))
		case "uniquelocal":
			policy = append(policy,
				netip.MustParsePrefix("10.0.0.0/8"),
				netip.MustParsePrefix("172.16.0.0/12"),
				netip.MustParsePrefix("192.168.0.0/16"),
				netip.MustParsePrefix("fc00::/7"),
			)
		default:
			prefix, err := passwordProxyPrefix(text)
			if err != nil {
				return nil, errTrustedProxies
			}
			policy = append(policy, prefix)
		}
	}
	return policy, nil
}

func passwordProxyPrefix(text string) (netip.Prefix, error) {
	addr, err := netip.ParseAddr(text)
	plainAddress := err == nil && addr.Zone() == ""
	if plainAddress {
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	prefix, err := netip.ParsePrefix(text)
	if err != nil {
		return netip.Prefix{}, err
	}
	mapped := prefix.Addr().Is4In6() && prefix.Bits() >= 96
	if mapped {
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96), nil
	}
	return prefix, nil
}

func (p passwordProxyPolicy) trusts(addr netip.Addr) bool {
	for _, prefix := range p {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Walk from the socket toward the client, stopping at the first untrusted hop.
func (p passwordProxyPolicy) client(peer netip.Addr, headers []string) netip.Addr {
	current := peer
	for i := len(headers) - 1; i >= 0; i-- {
		line := headers[i]
		for {
			if !p.trusts(current) {
				return current
			}
			comma := strings.LastIndexByte(line, ',')
			addr, err := netip.ParseAddr(strings.TrimSpace(line[comma+1:]))
			if err != nil {
				return peer
			}
			if addr.Zone() != "" {
				return peer
			}
			current = addr.Unmap()
			if comma < 0 {
				break
			}
			line = line[:comma]
		}
	}
	return current
}

func (s *Server) requestPasswordSource(r *http.Request) string {
	if IsOwnerRequest(r) {
		return "local_ipc"
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return "direct"
	}
	s.mu.Lock()
	policy := s.passwordProxies
	s.mu.Unlock()
	socketIP := peer.Addr().WithZone("").Unmap()
	forwarded := r.Header.Values("X-Forwarded-For")
	addr := policy.client(socketIP, forwarded)
	return "ip:" + addr.String()
}

func (s *Server) sinkPasswordSource(sink frameSink) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ownerSinks[sink] {
		return "local_ipc"
	}
	if s.isRelaySinkLocked(sink) {
		return "relay"
	}
	ws, ok := sink.(*wsSink)
	hasSource := ok && ws.passwordSource != ""
	if hasSource {
		return ws.passwordSource
	}
	return "direct"
}
