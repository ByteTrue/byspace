package daemon

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
)

// Initialize the worker's outbound transport only. Owner IPC, local health
// checks and loopback tools must not depend on a deployment HTTP proxy.
func configureProxy() {
	read := func(name string) *url.URL {
		for _, key := range []string{name, strings.ToUpper(name)} {
			raw := strings.TrimSpace(os.Getenv(key))
			if raw == "" {
				continue
			}
			if !strings.Contains(raw, "://") {
				raw = "http://" + raw
			}
			u, err := url.Parse(raw)
			if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" {
				return u
			}
			// Never include a URL or parsing error: these may contain credentials.
			fmt.Fprintln(os.Stderr, "Ignoring invalid proxy setting", key)
			if runtime.GOOS == "windows" {
				break
			}
		}
		return nil
	}
	plain, secure := read("http_proxy"), read("https_proxy")
	if secure == nil {
		secure = plain
	}
	bypass, ok := os.LookupEnv("no_proxy")
	if !ok {
		bypass = os.Getenv("NO_PROXY")
	}
	exclusions := strings.Fields(strings.ReplaceAll(strings.ToLower(bypass), ",", " "))
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		host := strings.ToLower(req.URL.Hostname())
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host).IsLoopback() {
			return nil, nil
		}
		tls := req.URL.Scheme == "https" || req.URL.Scheme == "wss"
		port := req.URL.Port()
		if port == "" {
			if tls {
				port = "443"
			} else {
				port = "80"
			}
		}
		for _, entry := range exclusions {
			if entry == "*" {
				return nil, nil
			}
			if domain, n, err := net.SplitHostPort(entry); err == nil {
				if port != n {
					continue
				}
				entry = domain
			}
			if _, network, err := net.ParseCIDR(entry); err == nil && network.Contains(net.ParseIP(host)) {
				return nil, nil
			}
			entry = strings.TrimPrefix(strings.TrimPrefix(strings.Trim(entry, "[]"), "*."), ".")
			if host == entry || strings.HasSuffix(host, "."+entry) {
				return nil, nil
			}
		}
		if tls {
			return secure, nil
		}
		return plain, nil
	}
	http.DefaultTransport = transport
}
