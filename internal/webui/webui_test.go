package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestWebUIHandlerRoutingAndCompression(t *testing.T) {
	mockFS := fstest.MapFS{
		"index.html":                      {Data: []byte("<html>app</html>")},
		"assets/main-0123456789abcdef.js": {Data: []byte("console.log(1)")},
		"assets/main-0123456789abcdef.js.br": {
			Data: []byte("brotli-bytes"),
		},
	}

	h := NewFSHandler(mockFS)
	if h == nil {
		t.Fatal("expected non-nil handler")
	}

	// 1. Excluded paths should not be served, including MCP, OAuth discovery and internal doors.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	if h.TryServe(rec, req) {
		t.Fatal("expected /api/health to be excluded")
	}
	for _, path := range []string{
		"/mcp", "/mcp/other", "/.well-known", "/.well-known/oauth-protected-resource",
		"/.well-known/other", "/_internal", "/_internal/other", "/_internal/mcp/agents",
	} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, path, nil)
		if h.TryServe(rec, req) {
			t.Fatalf("expected %s to be excluded from the SPA fallback", path)
		}
	}

	// 2. SPA fallback -> index.html with no-store
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/workspaces/123", nil)
	if !h.TryServe(rec, req) {
		t.Fatal("expected SPA route to be served")
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "<html>app</html>" {
		t.Fatalf("unexpected SPA response: %d %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected no-store on index.html, got %q", rec.Header().Get("Cache-Control"))
	}

	// 3. Hashed asset with precompressed brotli
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/main-0123456789abcdef.js", nil)
	req.Header.Set("Accept-Encoding", "gzip, br")
	if !h.TryServe(rec, req) {
		t.Fatal("expected hashed asset to be served")
	}
	if rec.Header().Get("Content-Encoding") != "br" {
		t.Fatalf("expected br encoding, got %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable cache header, got %q", rec.Header().Get("Cache-Control"))
	}
	if rec.Body.String() != "brotli-bytes" {
		t.Fatalf("unexpected body: %q", rec.Body.String())
	}

	// 4. Connection hint is injected without any password or local credential.
	loopbackHandler := NewFSHandler(mockFS).WithConnectionHint("BySpace").WithServerID("srv_local")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:6777/", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	loopbackHandler.ServeHTTP(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `"listen":"127.0.0.1:6777"`) || !strings.Contains(body, `"serverId":"srv_local"`) {
		t.Fatalf("expected connection hint with listen and serverId, got %q", body)
	}
	if strings.Contains(body, `"password"`) {
		t.Fatalf("connection hint must not carry a password or credential, got %q", body)
	}

	// 5. Default ports are materialized from the request scheme so a host header without a port
	// still yields a dialable listen address.
	cases := []struct {
		host    string
		forward string
		want    string
	}{
		{"example.com", "", `"listen":"example.com:80"`},
		{"example.com", "https", `"listen":"example.com:443"`},
		{"example.com:8443", "", `"listen":"example.com:8443"`},
		{"[::1]", "", `"listen":"[::1]:80"`},
		{"[::1]", "https", `"listen":"[::1]:443"`},
		{"[::1]:6777", "", `"listen":"[::1]:6777"`},
		{"2001:db8::1", "https", `"listen":"[2001:db8::1]:443"`},
	}
	for _, tc := range cases {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "http://placeholder/", nil)
		req.Host = tc.host
		if tc.forward != "" {
			req.Header.Set("X-Forwarded-Proto", tc.forward)
		}
		loopbackHandler.ServeHTTP(rec, req)
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("host %q forward %q: body %q missing %q", tc.host, tc.forward, rec.Body.String(), tc.want)
		}
	}
}
