package server

import (
	"net"
	"net/url"
	"os"
	"strings"
)

type mcpServerDaemonAddress struct {
	Host string
	Port int
}

func parseMCPServerURL(value string) (*url.URL, error) {
	return url.Parse(strings.TrimSpace(value))
}

func mcpURLHostname(parsed *url.URL) string {
	host := strings.ToLower(parsed.Hostname())
	return host
}

func mcpIsLoopbackHost(host string) bool {
	switch strings.ToLower(strings.Trim(host, "[]")) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func isHTTPSOrLoopbackURL(parsed *url.URL) bool {
	if parsed == nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "https" {
		return true
	}
	return scheme == "http" && mcpIsLoopbackHost(mcpURLHostname(parsed))
}

func mcpURLOrigin(parsed *url.URL) string {
	if parsed == nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	return scheme + "://" + strings.ToLower(parsed.Host)
}

func mcpOriginOf(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	return mcpURLOrigin(parsed)
}

func mcpInterfaceAddresses() []string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range interfaces {
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch value := addr.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil {
				continue
			}
			out = append(out, ip.String())
		}
	}
	return out
}

func mcpListenerHostsFor(host string) []string {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "0.0.0.0" || lower == "::" || lower == "[::]" {
		out := []string{"127.0.0.1", "localhost", "[::1]"}
		return append(out, mcpInterfaceAddresses()...)
	}
	if lower == "127.0.0.1" || lower == "localhost" || lower == "::1" {
		return []string{lower, "127.0.0.1", "localhost", "[::1]"}
	}
	return []string{lower}
}

func mcpAuthority(host string, port int) string {
	trimmed := strings.Trim(host, "[]")
	ip := net.ParseIP(trimmed)
	if ip != nil && ip.To4() == nil {
		return "[" + trimmed + "]:" + intToString(port)
	}
	return trimmed + ":" + intToString(port)
}

func intToString(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var buf [20]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func mcpKnownOrigins(daemon *mcpServerDaemonAddress, publicURL *string) []string {
	origins := make([]string, 0, 4)
	add := func(origin string) {
		if origin == "" {
			return
		}
		for _, existing := range origins {
			if existing == origin {
				return
			}
		}
		origins = append(origins, origin)
	}
	if publicURL != nil && *publicURL != "" {
		add(mcpOriginOf(*publicURL))
	}
	if daemon == nil {
		return origins
	}
	host := strings.ToLower(strings.TrimSpace(daemon.Host))
	for _, listenerHost := range mcpListenerHostsFor(host) {
		add(mcpOriginOf("http://" + mcpAuthority(strings.Trim(listenerHost, "[]"), daemon.Port)))
	}
	return origins
}

func mcpResolveRequestOrigin(origins []string, host, forwardedHost string) string {
	candidates := make([]string, 0, 2)
	if forwardedHost != "" {
		first := strings.TrimSpace(strings.Split(forwardedHost, ",")[0])
		if first != "" {
			candidates = append(candidates, strings.ToLower(first))
		}
	}
	if trimmed := strings.TrimSpace(host); trimmed != "" {
		candidates = append(candidates, strings.ToLower(trimmed))
	}
	for _, candidate := range candidates {
		for _, origin := range origins {
			parsed, err := url.Parse(origin)
			if err == nil && strings.ToLower(parsed.Host) == candidate {
				return origin
			}
		}
	}
	return ""
}

func mcpLANAddresses() []string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip != nil && !ip.IsLoopback() {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

func reachableMCPHost(host string) string {
	trimmed := strings.Trim(strings.TrimSpace(host), "[]")
	if trimmed == "" || trimmed == "0.0.0.0" || trimmed == "::" {
		return "127.0.0.1"
	}
	return trimmed
}

var _ = os.Getenv
