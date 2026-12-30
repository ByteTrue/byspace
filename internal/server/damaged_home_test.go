package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestColdStartDamagedConfig(t *testing.T) {
	testutil.IsolateAmbientEnv(t)
	t.Setenv("BYSPACE_PASSWORD", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	for _, tc := range []struct{ name, body, reason string }{
		{"missing", "", ""},
		{"empty", "", "empty"},
		{"stale", `{"version":2}`, "version"},
		{"unreadable", "", "unreadable"},
		{"broken", `{"daemon":{"auth":"private-marker"`, "malformed"},
		{"shape", `{"daemon":null}`, "malformed"},
		{"auth", `{"daemon":{"auth":{"password":false}}}`, "auth"},
		{"blank", `{"auth":{"password":" "}}`, "auth"},
		{"invalid hash", `{"daemon":{"auth":{"password":"private-marker"}}}`, "auth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.json")
			switch tc.name {
			case "missing":
			case "unreadable":
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			default:
				writeFixtureConfig(t, path, tc.body)
				writeFixtureConfig(t, path+".bak", `{"daemon":{}}`)
			}
			srv, err := New(isolatedStartupOptions(t, dir))
			if srv != nil {
				defer srv.Close()
			}
			if tc.reason == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("damaged home admitted at startup")
			}
			if !strings.Contains(err.Error(), tc.reason) || !strings.Contains(err.Error(), "config.json") || strings.Contains(err.Error(), "private-marker") {
				t.Fatalf("unsafe or missing recovery diagnostic: %v", err)
			}
			if tc.name != "unreadable" {
				if got, err := os.ReadFile(path); err != nil || string(got) != tc.body {
					t.Fatal("startup changed damaged bytes")
				}
			}
		})
	}
}

func writeFixtureConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsDamagedAuth(t *testing.T) {
	clearAdmissionOverrides(t)
	srv := newFactoryTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "fixture-secret")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws, _ := newOwnerTestServer(t, srv).dialAndReadHello(t, ctx, nil)
	path := filepath.Join(srv.HomeDir(), "config.json")
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ body, reason string }{
		{"", "empty"},
		{`{"daemon":`, "malformed"},
		{"{\"version\":2}", "version"},
		{`{"daemon":{"auth":{"password":null,"secret":"private-marker"}}}`, "auth"},
		{"", "missing"},
		{"", "unreadable"},
	} {
		if tc.reason == "unreadable" {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		} else if tc.reason == "missing" {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		} else {
			writeFixtureConfig(t, path, tc.body)
		}
		for _, action := range []string{"get", "reload", "set"} {
			id := tc.reason + action
			req := map[string]any{"type": "daemon.config." + action + ".request", "requestId": id}
			if action == "set" {
				req["config"] = map[string]any{"appendSystemPrompt": "unsafe"}
			}
			sendSessionFrame(t, ctx, ws, req)
			kind, response := readSessionResponseForTestRequest(t, ctx, ws, id)
			message, _ := response["error"].(string)
			code := "daemon_config_invalid"
			if action == "get" {
				code = "daemon_config_" + tc.reason
			}
			if kind != "rpc_error" || response["code"] != code || !strings.Contains(message, tc.reason) || strings.Contains(message, "private-marker") {
				t.Errorf("%s: %s, missing safe diagnostic", id, kind)
			}
		}
		checkProtectedStatus(t, srv)
		switch tc.reason {
		case "unreadable":
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		case "missing":
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("missing config recreated")
			}
		default:
			if got, err := os.ReadFile(path); err != nil || string(got) != tc.body {
				t.Error("unsafe Settings write")
			}
		}
	}
	writeFixtureConfig(t, path, string(valid))
	reloadConfig(t, ctx, ws)
	checkProtectedStatus(t, srv)
}

func checkProtectedStatus(t *testing.T, srv *Server) {
	t.Helper()
	for password, want := range map[string]int{"": http.StatusUnauthorized, "fixture-secret": http.StatusOK} {
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		if password != "" {
			req.Header.Set("Authorization", "Bearer "+password)
		}
		result := httptest.NewRecorder()
		srv.ServeHTTP(result, req)
		if result.Code != want {
			t.Errorf("status %d, want %d", result.Code, want)
		}
	}
}

func TestDamagedCredentialHome(t *testing.T) {
	clearAdmissionOverrides(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp-server-credentials.json")
	const damaged = `{"credentials":["private-marker"`
	writeFixtureConfig(t, path, damaged)
	srv := newFactoryTestServer(t, dir)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, _ := newOwnerTestServer(t, srv).dialAndReadHello(t, ctx, nil)
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "mcp_server.tokens.create.request", "requestId": "broken", "label": "fixture", "permissions": []string{"daemon.read"}})
	kind, response := readSessionResponseForTestRequest(t, ctx, ws, "broken")
	message, _ := response["error"].(string)
	if kind != "rpc_error" || !strings.Contains(message, "mcp-server-credentials.json") || strings.Contains(message, "private-marker") || response["token"] != nil {
		t.Errorf("unsafe credential response %s", kind)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != damaged {
		t.Error("damaged credentials overwritten")
	}
}

func TestRepairedConfigKeepsRevocationAcrossStarts(t *testing.T) {
	clearAdmissionOverrides(t)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	dir := t.TempDir()
	isolatedServerOptions(t, Options{HomeDir: dir, SkipProviderCatalogWarmup: true})
	st := store.New(dir)
	hash, err := fastDaemonPasswordHash("fixture-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDaemonPasswordHash(hash); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	credentials := newMCPCredentialStore(dir)
	row, token, err := credentials.issue("revoked", "token", []string{"daemon.read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, sibling, err := credentials.issue("sibling", "token", []string{"daemon.read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := os.ReadFile(credentials.path())
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureConfig(t, credentials.path()+".bak", string(stale))
	previous := newMCPCredentialStore(dir)
	if !credentials.revoke(row["id"].(string)) {
		t.Fatal("revoke failed")
	}
	if _, _, err := previous.issue("stale", "token", []string{"daemon.read"}, nil, nil); err == nil {
		t.Fatal("stale write restored revoked access")
	}
	writeFixtureConfig(t, path+".bak", `{"daemon":{}}`)
	writeFixtureConfig(t, path, `{"daemon":`)
	if srv, err := New(isolatedStartupOptions(t, dir)); err == nil {
		srv.Close()
		t.Fatal("started from stale backup")
	}
	writeFixtureConfig(t, path, string(original))
	for range 2 {
		srv, err := New(isolatedStartupOptions(t, dir))
		if err != nil {
			t.Fatal(err)
		}
		checkProtectedStatus(t, srv)
		accepted := map[string]struct{}{"token": {}}
		if srv.mcpServer.credentials.authenticate(token, accepted) != nil || srv.mcpServer.credentials.authenticate(sibling, accepted) == nil {
			t.Error("revocation or sibling access changed")
		}
		if err := srv.Close(); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(original) {
			t.Fatal("restart changed provider settings or password")
		}
	}
}

// The ordinary adapter writes config.json. Cold start must see the original
// bytes (including absence), so disable warmup and pin launchers without
// loading or persisting anything in the home.
func isolatedStartupOptions(t *testing.T, dir string) Options {
	t.Helper()
	for _, spec := range providers.BuiltinProviders() {
		t.Setenv(strings.ToUpper(strings.ReplaceAll(spec.ID, "-", "_"))+"_COMMAND", filepath.Join(dir, "uninstalled-providers", spec.ID))
	}
	return Options{HomeDir: dir, SkipProviderCatalogWarmup: true, PiCommand: filepath.Join(dir, "missing-pi")}
}
