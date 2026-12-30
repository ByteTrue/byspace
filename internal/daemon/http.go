package daemon

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/ByteTrue/byspace/internal/config"
)

func hostAllowed(host string, p config.Policy) bool {
	u, err := url.Parse("http://" + host)
	if err != nil || u.User != nil || u.Path != "" || u.Host != host || u.Hostname() == "" {
		return false
	}
	name := strings.ToLower(u.Hostname())
	if p.AllHosts || name == "localhost" || strings.HasSuffix(name, ".localhost") || net.ParseIP(name) != nil {
		return true
	}
	for _, s := range p.Hosts {
		s = strings.ToLower(strings.TrimSpace(s))
		if name == s || strings.HasPrefix(s, ".") && (name == s[1:] || strings.HasSuffix(name, s)) {
			return true
		}
	}
	return false
}

func trusted(remote string, p config.Policy) bool {
	if p.AllProxies {
		return true
	}
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, s := range p.Proxies {
		if s == "loopback" && ip.IsLoopback() || s == "linklocal" && ip.IsLinkLocalUnicast() || s == "uniquelocal" && ip.IsPrivate() {
			return true
		}
		if prefix, err := netip.ParsePrefix(s); err == nil && prefix.Contains(ip) {
			return true
		}
		if addr, err := netip.ParseAddr(s); err == nil && addr.Unmap() == ip {
			return true
		}
	}
	return false
}

func protected(next http.Handler, pointer *atomic.Pointer[config.Policy]) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := *pointer.Load()
		if !hostAllowed(r.Host, p) {
			http.Error(w, "Invalid Host", http.StatusForbidden)
			return
		}
		if !trusted(r.RemoteAddr, p) {
			r.Header.Del("X-Forwarded-Proto")
		}
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https") {
			scheme = "https"
		}
		r.URL.Scheme = scheme
		if values := r.Header.Values("Origin"); len(values) > 1 || len(values) == 1 && values[0] == "" {
			http.Error(w, "Invalid Origin", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || origin != u.Scheme+"://"+u.Host || origin != scheme+"://"+r.Host && !slices.Contains(p.Origins, origin) {
				http.Error(w, "Invalid Origin", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			if r.Method == "OPTIONS" {
				w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// HTTP bearer authorization is independent of a saved WebSocket login.
func (a *access) status(listen string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		a.mu.Lock()
		hash := a.password
		a.mu.Unlock()
		ok := false
		if token := bearer(r); hash != "" && token != "" {
			var throttle bool
			ok, throttle = a.limiter.verify(sourceIP(r.RemoteAddr), token, hash)
			if throttle {
				http.Error(w, "Too many attempts", http.StatusTooManyRequests)
				return
			}
		}
		a.mu.Lock()
		authorized := ok && a.password == hash && a.data.Accounts[0].can("daemon.read")
		a.mu.Unlock()
		if !authorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Authentication required", http.StatusUnauthorized)
			return
		}
		name, _ := os.Hostname()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result{"status": "server_info", "serverId": a.serverID, "hostname": name, "listen": listen, "passwordConfigured": true, "passwordManagedByEnv": a.envPassword})
	}
}
