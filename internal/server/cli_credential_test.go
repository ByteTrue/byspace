package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/webui"
	"golang.org/x/crypto/bcrypt"
)

func newTestServer(t *testing.T, homeDir string) *Server {
	t.Helper()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// newIsolatedTestServer disables Home/Chief bootstrap so tests unrelated to Home/Chief stay
// fast and isolated from local machine home state.
func newIsolatedTestServer(t *testing.T, homeDir string) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	return newTestServer(t, homeDir)
}

// setDaemonPassword stores the daemon password a test has to authenticate against.
func setDaemonPasswordHashForTest(t *testing.T, srv *Server, hash string) {
	t.Helper()
	if err := srv.Store().SetDaemonPasswordHash(hash); err != nil {
		t.Fatal(err)
	}
	if srv.passwords != nil {
		srv.passwords.reloadFromPersisted(hash)
	}
}

func setDaemonPassword(t *testing.T, srv *Server, plaintext string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(plaintext), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	setDaemonPasswordHashForTest(t, srv, string(hash))
}

// The bundled web UI must load on a password-protected daemon.
//
// Static app files load without the daemon password while every API and WebSocket call behind
// them stays protected. The browser then authenticates through the host refusal password prompt.
func TestWebUIIsServedBeforeAuth(t *testing.T) {
	webDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<!doctype html><title>app</title>"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", WebUI: webui.NewFSHandler(os.DirFS(webDir))}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	setDaemonPassword(t, srv, "hunter2")

	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200: the app shell must load without a password", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "<title>app</title>") {
		t.Fatalf("body = %q, want the index document", recorder.Body.String())
	}

	// The API behind it stays protected.
	recorder = httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/status = %d, want 401", recorder.Code)
	}

	// The WebSocket upgrade is admitted and decides auth in hello, so a plain GET without upgrade
	// answers upgrade-required rather than unauthorized.
	wsRecorder := httptest.NewRecorder()
	srv.ServeHTTP(wsRecorder, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if wsRecorder.Code != http.StatusUpgradeRequired {
		t.Fatalf("GET /ws = %d, want 426", wsRecorder.Code)
	}
}

func TestWebUIInjectsServerHintWithoutAnyCredential(t *testing.T) {
	webDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<!doctype html><head><title>app</title></head><body>ok</body>"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", WebUI: webui.NewFSHandler(os.DirFS(webDir))}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	setDaemonPassword(t, srv, "hunter2")

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:6777/", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Host = "127.0.0.1:6777"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"serverId":"`+srv.ServerID()+`"`) {
		t.Fatalf("index.html missing server id hint: %s", body)
	}
	if strings.Contains(body, `"password"`) || strings.Contains(body, "hunter2") {
		t.Fatalf("Local Web hint must not carry any password or credential: %s", body)
	}
}
