package server

import (
	"net/http"
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
)

// Daemon password authentication, ported from auth.ts.
//
// The daemon is reachable from anything that can open a loopback connection, and a relay or
// tunnel makes it reachable from further away. Without this an operator who sets a password
// gets a daemon that accepts every request anyway — the setting existed in the config but
// nothing enforced it.

// passwordBcryptCost matches the node daemon so an existing hash verifies unchanged.
const passwordBcryptCost = 12

// bearerFreeRoutes never require a password: health is what a client probes before it has one,
// and the file download route carries its own token.
var bearerFreeRoutes = map[string]bool{
	"/health":             true,
	"/api/health":         true,
	"/api/files/download": true,
	// Self-authenticating: per-agent capability tokens, local IPC, or the daemon password.
	"/_internal/mcp/agents": true,
}

// ShouldBypassBearerAuth reports whether a request skips password auth.
func ShouldBypassBearerAuth(method, path string) bool {
	if method == http.MethodOptions {
		return true
	}
	return bearerFreeRoutes[path]
}

// ExtractHTTPBearerToken reads a single-token `Authorization: Bearer …` header.
//
// A header with extra parts is rejected rather than parsed loosely: accepting `Bearer a b`
// would let a proxy or a bug smuggle a second token past the comparison.
func ExtractHTTPBearerToken(header string) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(header))
	if len(fields) != 2 || fields[0] != "Bearer" {
		return "", false
	}
	return fields[1], true
}

// HashDaemonPassword produces the stored bcrypt hash.
func HashDaemonPassword(password string) (string, error) {
	return store.HashDaemonPassword(password)
}

// VerifyDaemonPassword checks a presented password against the stored hash.
//
// bcrypt's own comparison is constant-time; the empty-password case means "no auth configured"
// and is handled by the caller so that a misread config cannot silently open the daemon.
func VerifyDaemonPassword(hash, password string) bool {
	return store.VerifyDaemonPassword(hash, password)
}

// daemonPasswordHash returns the configured bcrypt hash, or "" when auth is off.
//
// The live store is authoritative, but it follows the persisted hash so direct config edits and
// tests that seed the store see the same answer as a request path that persists through the store.
func (s *Server) daemonPasswordHash() string {
	if s.passwords != nil {
		return s.passwords.getHash()
	}
	// Minimal test servers have no store. A nil store has no password, which is also the
	// answer that disables every gate depending on one.
	if s.store == nil {
		return ""
	}
	return s.store.DaemonPasswordHash()
}

// verifyDaemonPassword checks a presented password through the shared limiter and version check.
func (s *Server) verifyDaemonPassword(candidate string) passwordVerifyResult {
	if s.passwords != nil {
		return s.passwords.verify(candidate)
	}
	hash := s.daemonPasswordHash()
	if hash == "" {
		return passwordVerifyResult{OK: true}
	}
	return passwordVerifyResult{OK: VerifyDaemonPassword(hash, candidate)}
}

// requestBearerToken reads the HTTP Authorization bearer for the password middleware.
func requestBearerToken(r *http.Request) (string, bool) {
	return ExtractHTTPBearerToken(r.Header.Get("Authorization"))
}
