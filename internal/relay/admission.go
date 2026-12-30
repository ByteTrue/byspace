package relay

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/gorilla/websocket"
)

type route struct {
	serverID string
	version  string
}

type endpoint struct {
	route
	connectionID string
	server       bool
}

var (
	validID    = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,256}$`)
	reservedID = regexp.MustCompile(`^rt-[a-z2-7]{52}$`)
)

func admit(w http.ResponseWriter, r *http.Request) (endpoint, bool) {
	reject := func() (endpoint, bool) {
		http.Error(w, "Invalid relay parameters", http.StatusBadRequest)
		return endpoint{}, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return reject()
	}
	for key, values := range q {
		if len(values) != 1 {
			return reject()
		}
		switch key {
		case "v", "role", "serverId", "connectionId":
		default:
			return reject()
		}
	}
	version := strings.TrimSpace(q.Get("v"))
	if version == "" {
		version = "1"
	}
	role := q.Get("role")
	id := q.Get("serverId")
	conn := strings.TrimSpace(q.Get("connectionId"))
	if (version != "2" && version != "1") || (role != "server" && role != "client") || id == "" {
		return reject()
	}
	if role == "server" {
		if reason := verifyRoute(id, r.Header.Values("Authorization")); reason != "" {
			// Fixed wire name used by existing clients, independent of product brand.
			w.Header().Set("x-paseo-relay-error", reason)
			http.Error(w, "Forbidden", http.StatusForbidden)
			return endpoint{}, false
		}
	}
	if !validID.MatchString(id) || (conn != "" && !validID.MatchString(conn)) {
		return reject()
	}
	if version == "1" {
		conn = ""
	}
	return endpoint{route: route{id, version}, connectionID: conn, server: role == "server"}, true
}

// Match the preimage.v1 admission contract in packages/relay/src/route-auth.ts.
// A legacy server ID is only a routing label. Neither route form grants login.
func verifyRoute(id string, headers []string) string {
	if len(id) < 3 || !strings.EqualFold(id[:3], "rt-") {
		return ""
	}
	if !reservedID.MatchString(id) {
		return "route_denied"
	}
	if len(headers) == 0 || (len(headers) == 1 && strings.TrimSpace(headers[0]) == "") {
		return "missing_auth"
	}
	if len(headers) != 1 {
		return "invalid_auth"
	}
	scheme, token, ok := strings.Cut(headers[0], " ")
	encoded, valid := strings.CutPrefix(token, "preimage.v1.")
	if !ok || !strings.EqualFold(scheme, "Bearer") || !valid || len(encoded) != 43 {
		return "invalid_auth"
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(secret) != 32 {
		return "invalid_auth"
	}
	sum := sha256.Sum256(append([]byte("paseo-relay-route/1"), secret...))
	expected := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
	if subtle.ConstantTimeCompare([]byte(id[3:]), []byte(expected)) != 1 {
		return "route_denied"
	}
	return ""
}

// The standalone relay has no embedded browser app. Browser origins are
// explicitly selected by its operator. Native SDKs do not send Origin.
type origins map[string]bool

func (allowed origins) add(value string) error {
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme+"://"+u.Host != value || strings.Contains(value, "*") {
		return errors.New("expected an exact browser origin")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return errors.New("browser origin must use HTTPS outside loopback")
	}
	allowed[value] = true
	return nil
}

func (allowed origins) permits(r *http.Request) bool {
	values := r.Header.Values("Origin")
	return len(values) == 0 || (len(values) == 1 && r.URL.Query().Get("role") == "client" && allowed[values[0]])
}

func loopback(host string) bool { return host == "localhost" || net.ParseIP(host).IsLoopback() }

// Filter the wire envelope only. The peers verify the actual handshake,
// choose the security mode and authenticate records end-to-end.
func (p *peer) accepts(f frame) bool {
	if p.isControl() {
		return true
	}
	if f.kind == websocket.TextMessage && len(f.data) <= 4096 && len(f.data) > 0 && f.data[0] == '{' {
		var msg struct {
			Type      string `json:"type"`
			Key       string `json:"key"`
			Protected *struct {
				Version int    `json:"v"`
				Message string `json:"message"`
			} `json:"protected"`
			Capabilities *struct {
				Binary bool `json:"binaryCiphertext"`
			} `json:"capabilities"`
		}
		dec := json.NewDecoder(bytes.NewReader(f.data))
		dec.DisallowUnknownFields()
		if dec.Decode(&msg) != nil || dec.Decode(new(any)) != io.EOF {
			return false
		}
		if msg.Protected != nil && (msg.Protected.Version != 1 || msg.Protected.Message == "") {
			return false
		}
		if p.server {
			if msg.Type != "e2ee_ready" || msg.Key != "" {
				return false
			}
		} else {
			key, err := base64.StdEncoding.Strict().DecodeString(msg.Key)
			if msg.Type != "e2ee_hello" || err != nil || len(key) != 32 {
				return false
			}
		}
		p.handshake = true
		return true
	}
	if !p.handshake || len(f.data) == 0 {
		return false
	}
	if f.kind == websocket.BinaryMessage {
		return true
	}
	// Older peers and text-only transports encode encrypted records as base64.
	if len(f.data)%4 != 0 {
		return false
	}
	for _, b := range bytes.TrimRight(f.data, "=") {
		if !(b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '+' || b == '/') {
			return false
		}
	}
	return true
}
