package daemon

import (
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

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
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin != scheme+"://"+r.Host && !slices.Contains(p.Origins, origin) {
				http.Error(w, "Invalid Origin", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// A Web page never inherits the native owner channel, even on loopback.
// Keep the pre-login handshake understood by both legacy and current clients.
func requireLogin(w http.ResponseWriter, r *http.Request) {
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return
	}
	upgrade := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }} // protected validates origins first.
	ws, err := upgrade.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 10)
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hello struct {
		Type            string
		ProtocolVersion int
		Capabilities    map[string]json.RawMessage
	}
	if err := ws.ReadJSON(&hello); err != nil || hello.Type != "hello" {
		return
	}
	ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
	code, message := 4401, "Authentication required"
	if hello.ProtocolVersion != 1 || string(hello.Capabilities["evolvable_hello_rejection"]) != "true" {
		code, message = 4003, "Incompatible protocol"
		ws.WriteJSON(result{"type": "hello.rejected", "reason": "incompatible_protocol", "accepts": []string{}})
	} else {
		ws.WriteJSON(result{"type": "hello.rejected", "reason": "auth_required", "accepts": []string{"device_auth", "invite"}})
	}
	ws.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(code, message))
}
