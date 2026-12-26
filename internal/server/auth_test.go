package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// A header with extra parts is rejected rather than parsed loosely: accepting "Bearer a b"
// would let a proxy or a bug smuggle a second token past the comparison.
func TestExtractHTTPBearerToken(t *testing.T) {
	cases := map[string]struct {
		token string
		ok    bool
	}{
		"Bearer abc123":     {"abc123", true},
		"Bearer   abc123  ": {"abc123", true},
		"bearer abc123":     {"", false}, // scheme is case-sensitive per the node implementation
		"Bearer":            {"", false},
		"Bearer a b":        {"", false},
		"Basic abc":         {"", false},
		"":                  {"", false},
	}
	for header, want := range cases {
		got, ok := ExtractHTTPBearerToken(header)
		if got != want.token || ok != want.ok {
			t.Fatalf("ExtractHTTPBearerToken(%q) = %q,%v want %q,%v", header, got, ok, want.token, want.ok)
		}
	}
}

// MCP HTTP bearer headers must parse exactly like every other bearer-authenticated entry point.
func TestMCPBearerTokenUsesSharedHTTPBearerParser(t *testing.T) {
	headers := []string{
		"Bearer abc123",
		"Bearer   abc123  ",
		"  Bearer abc123",
		"Bearer\tabc123",
		"bearer abc123",
		"Bearer",
		"Bearer a b",
		"Basic abc",
		"",
	}
	for _, header := range headers {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		gotToken, gotOK := mcpBearerToken(req)
		wantToken, wantOK := ExtractHTTPBearerToken(header)
		if gotToken != wantToken || gotOK != wantOK {
			t.Fatalf("mcpBearerToken(%q) = %q,%v want %q,%v from ExtractHTTPBearerToken", header, gotToken, gotOK, wantToken, wantOK)
		}
	}
}

// Health and the file download route must stay reachable before a client has a password, or the
// app could never discover the daemon it needs to authenticate against.
//
// /health belongs here next to /api/health for the same reason: `byspace daemon start` and the
// container health check probe it before they have a token. Leaving it out made a daemon with a
// password configured look like one that never came up.
func TestShouldBypassBearerAuth(t *testing.T) {
	bypass := []struct{ method, path string }{
		{"OPTIONS", "/ws"},
		{"GET", "/health"},
		{"GET", "/api/health"},
		{"GET", "/api/files/download"},
	}
	for _, c := range bypass {
		if !ShouldBypassBearerAuth(c.method, c.path) {
			t.Fatalf("%s %s must bypass auth", c.method, c.path)
		}
	}
	if ShouldBypassBearerAuth("GET", "/ws") || ShouldBypassBearerAuth("POST", "/api/terminal-activity") {
		t.Fatal("those routes require auth")
	}
}

// A daemon with a password must still answer /health without one.
//
// The list above is easy to satisfy while the middleware still rejects the request — the bug this
// guards was exactly that shape: the bypass list was right about /api/health and wrong about
// /health, and the readiness probe that `daemon start` uses asks /health. So drive the real
// handler rather than the predicate.
func TestHealthStaysReachableWithAPasswordConfigured(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	hash, err := HashDaemonPassword("hunter2")
	if err != nil {
		t.Fatal(err)
	}
	setDaemonPasswordHashForTest(t, srv, hash)

	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("/health = %d with a password configured, want 200 so a readiness probe can answer",
			recorder.Code)
	}

	// Everything else must still be gated, or the exemption has quietly turned into open access.
	denied := httptest.NewRecorder()
	srv.ServeHTTP(denied, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("/api/status = %d without a token, want 401", denied.Code)
	}
}

func TestPasswordHashRoundTrip(t *testing.T) {
	hash, err := HashDaemonPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyDaemonPassword(hash, "correct horse battery staple") {
		t.Fatal("correct password rejected")
	}
	if VerifyDaemonPassword(hash, "wrong") {
		t.Fatal("wrong password accepted")
	}
	// An empty hash means auth is off; Verify must say "no", never "yes".
	if VerifyDaemonPassword("", "") {
		t.Fatal("empty hash must not verify")
	}
}
