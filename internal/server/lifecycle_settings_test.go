package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

// The lifecycle settings — the update preferences, keep-awake and start-at-login — live in the
// daemon's configuration and are read and written through the one configuration channel, over the
// same RPC every door uses. A door renders what the daemon reports; none of them keeps a settings
// store of its own.

// readDaemonConfig asks the daemon for its configuration the way a door does.
func readDaemonConfig(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "daemon.config.get.request",
		"requestId": "req_lifecycle_config",
	})
	resp := readUntilSessionType(t, ctx, ws, "daemon.config.get.response", "")
	config, _ := resp["config"].(map[string]any)
	if config == nil {
		t.Fatalf("the daemon's answer carried no configuration: %+v", resp)
	}
	return config
}

func blockConfigWrites(t *testing.T, srv *Server) {
	t.Helper()
	path := filepath.Join(srv.HomeDir(), "config.lock")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonConfigPersistenceFailure(t *testing.T) {
	sandboxUserHome(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, ws := dialUpdateSession(t, srv)
	blockConfigWrites(t, srv)
	applied := make(chan bool, 2)
	srv.SetStartAtLoginApplier(func(v bool, persist func() error) error { applied <- v; return persist() })
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "daemon.config.set.request", "requestId": "settings", "config": map[string]any{"startAtLogin": false}})
	kind, resp := readSessionResponseForTestRequest(t, ctx, ws, "settings")
	if kind != "daemon.config.set.response" || resp["error"] == nil || resp["config"].(map[string]any)["startAtLogin"] != true {
		t.Errorf("configuration error missing: %s %v", kind, resp["error"])
	}
	if len(applied) != 0 {
		t.Error("changed registration before acquiring config lock")
	}
	// A following request is a barrier for changes broadcast by the settings handler.
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "ping", "requestId": "barrier"})
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := matchSessionFrame(data, "status", "daemon_config_changed"); ok {
			t.Error("broadcast uncommitted settings")
		}
		if _, ok := matchSessionFrame(data, "pong", ""); ok {
			break
		}
	}
	for _, op := range []string{"agent.skills.save_selection.request", "agent.skills.uninstall.request"} {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": op, "requestId": op, "selection": map[string]any{"mode": "custom", "skills": []any{}}, "targets": []string{"agents"}})
		kind, resp := readSessionResponseForTestRequest(t, ctx, ws, op)
		if kind != "rpc_error" || resp["code"] != "skills_save_failed" {
			t.Errorf("%s: %s %v", op, kind, resp["error"])
		}
	}
}

// Writing the lifecycle settings through the configuration channel stores them, and the daemon
// applies the start-at-login preference to the machine through the executor it was given.
func TestDaemonConfigWritesLifecycleSettingsAndAppliesStartAtLogin(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	var mu sync.Mutex
	var applied []bool
	srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
		mu.Lock()
		defer mu.Unlock()
		applied = append(applied, enabled)
		return persist()
	})
	ctx, ws := dialUpdateSession(t, srv)

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "daemon.config.set.request",
		"requestId": "req_lifecycle_write",
		"config": map[string]any{
			"update": map[string]any{
				"autoCheck":            false,
				"autoDownload":         false,
				"idleAutoRestart":      false,
				"checkIntervalMinutes": 30,
			},
			"keepAwake":    "off",
			"startAtLogin": false,
		},
	})
	resp := readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("the daemon rejected the lifecycle settings: %s", errText)
	}

	config := readDaemonConfig(t, ctx, ws)
	update, _ := config["update"].(map[string]any)
	if update["autoCheck"] != false || update["autoDownload"] != false || update["idleAutoRestart"] != false {
		t.Fatalf("update preferences = %+v, want every preference the write turned off", update)
	}
	if update["checkIntervalMinutes"] != float64(30) {
		t.Fatalf("check interval = %v, want the thirty minutes that were written", update["checkIntervalMinutes"])
	}
	if config["keepAwake"] != "off" {
		t.Fatalf("keep awake = %v, want the level that was written", config["keepAwake"])
	}
	if config["startAtLogin"] != false {
		t.Fatalf("start at login = %v, want the preference that was written", config["startAtLogin"])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(applied) != 1 || applied[0] != false {
		t.Fatalf("the machine was asked to start at login %v, want once with the written preference", applied)
	}
}

// A lifecycle setting that is not one the daemon understands is reported next to the edit that
// caused it, and neither the configuration nor the machine changes.
func TestDevelopmentModeDisablesMachineLifecycleAutomation(t *testing.T) {
	t.Setenv("BYSPACE_DEV_MODE", "1")
	if ResolveStartAtLogin(true) || ResolveStartAtLogin(nil) {
		t.Fatal("development mode resolved start-at-login as enabled")
	}
	prefs := ResolveUpdatePreferences(map[string]any{
		"autoCheck": true, "autoDownload": true, "idleAutoRestart": true,
	})
	if prefs.AutoCheck || prefs.AutoDownload || prefs.IdleAutoRestart {
		t.Fatalf("development update preferences = %+v, want all automatic actions off", prefs)
	}

	srv := newIsolatedTestServer(t, t.TempDir())
	srv.Store().SaveDaemonConfig(map[string]any{
		"startAtLogin": true,
		"update":       map[string]any{"autoCheck": true, "autoDownload": true, "idleAutoRestart": true},
	})
	var applied []bool
	srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
		applied = append(applied, enabled)
		return persist()
	})
	if err := srv.ApplyStartAtLogin(); err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 || applied[0] {
		t.Fatalf("development mode applied start-at-login %v, want once with false", applied)
	}
	config, err := srv.loadDaemonConfigView()
	if err != nil {
		t.Fatal(err)
	}
	if config["startAtLogin"] != false {
		t.Fatalf("development config startAtLogin = %v, want false", config["startAtLogin"])
	}
	update, _ := config["update"].(map[string]any)
	if update["autoCheck"] != false || update["autoDownload"] != false || update["idleAutoRestart"] != false {
		t.Fatalf("development config update = %+v, want all automatic actions false", update)
	}
}

func TestDaemonConfigRejectsAMalformedLifecycleSetting(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	var mu sync.Mutex
	var applied []bool
	srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
		mu.Lock()
		defer mu.Unlock()
		applied = append(applied, enabled)
		return persist()
	})
	ctx, ws := dialUpdateSession(t, srv)

	patches := []struct {
		name  string
		patch map[string]any
	}{
		{"a keep-awake level the daemon does not know", map[string]any{"keepAwake": "sometimes"}},
		{"a start-at-login preference that is not a boolean", map[string]any{"startAtLogin": "yes"}},
	}
	for _, tc := range patches {
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type":      "daemon.config.set.request",
			"requestId": "req_lifecycle_bad",
			"config":    tc.patch,
		})
		resp := readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
		if errText, _ := resp["error"].(string); errText == "" {
			t.Fatalf("%s was accepted", tc.name)
		}
	}

	config := readDaemonConfig(t, ctx, ws)
	if config["keepAwake"] != "system" || config["startAtLogin"] != true {
		t.Fatalf("the rejected writes changed the configuration: %+v", config)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(applied) != 0 {
		t.Fatalf("a rejected write reached the machine: %v", applied)
	}
}

// writeEditedLifecycleTestConfig replaces the file like a user editing settings.
func writeEditedLifecycleTestConfig(t *testing.T, home string) {
	t.Helper()
	// A settings edit must not discard the fixture's explicit provider boundary.
	edited, err := json.Marshal(map[string]any{
		"version": 1,
		"daemon": map[string]any{
			"keepAwake":    "display",
			"startAtLogin": false,
			"providers":    store.New(home).LoadDaemonConfig()["providers"],
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config.json"), edited, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A hand-edited configuration is applied by a reload: the lifecycle settings are reloadable, so
// no restart is scheduled for them, and the machine follows the start-at-login preference the file
// now carries.
func TestReloadAppliesTheLifecycleSettingsFromDisk(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	var mu sync.Mutex
	var applied []bool
	srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
		mu.Lock()
		defer mu.Unlock()
		applied = append(applied, enabled)
		return persist()
	})
	ctx, ws := dialUpdateSession(t, srv)

	writeEditedLifecycleTestConfig(t, home)

	report := reloadConfig(t, ctx, ws)
	appliedPaths, _ := report["appliedPaths"].([]any)
	restartRequired, _ := report["restartRequiredPaths"].([]any)
	for _, path := range []string{"daemon.keepAwake", "daemon.startAtLogin"} {
		if !slices.Contains(appliedPaths, any(path)) {
			t.Fatalf("appliedPaths = %v, want %s", report["appliedPaths"], path)
		}
		if slices.Contains(restartRequired, any(path)) {
			t.Fatalf("restartRequiredPaths = %v, want no restart for %s", report["restartRequiredPaths"], path)
		}
	}

	config := readDaemonConfig(t, ctx, ws)
	if config["keepAwake"] != "display" || config["startAtLogin"] != false {
		t.Fatalf("the reloaded configuration reads %+v, want the settings the file carries", config)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(applied) != 1 || applied[0] != false {
		t.Fatalf("the machine was asked to start at login %v, want once with the reloaded preference", applied)
	}
}

// The removed desktop settings file is ignored rather than migrated: a home that still carries one
// reports the daemon's defaults, and the file is left exactly where it was.
func TestDaemonIgnoresTheDesktopSettingsFile(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, "desktop.json")
	contents := []byte(`{"keepAwake":"off","noAutoUpdate":true,"updateEvery":60,"noAutoDownload":true,"autoRestart":true}`)
	if err := os.WriteFile(legacy, contents, 0o600); err != nil {
		t.Fatal(err)
	}

	srv := newIsolatedTestServer(t, home)
	ctx, ws := dialUpdateSession(t, srv)

	config := readDaemonConfig(t, ctx, ws)
	update, _ := config["update"].(map[string]any)
	if update["autoCheck"] != true || update["autoDownload"] != true || update["idleAutoRestart"] != true {
		t.Fatalf("update preferences = %+v, want the daemon's defaults rather than the file's", update)
	}
	if update["checkIntervalMinutes"] != float64(360) {
		t.Fatalf("check interval = %v, want the daemon's six hours rather than the file's", update["checkIntervalMinutes"])
	}
	if config["keepAwake"] != "system" || config["startAtLogin"] != true {
		t.Fatalf("the daemon read the desktop settings file: %+v", config)
	}

	after, err := os.ReadFile(legacy)
	if err != nil || !bytes.Equal(after, contents) {
		t.Fatalf("the ignored file was changed: %v, %q", err, after)
	}
}

// The desktop settings endpoint is gone: the lifecycle settings are read and written through the
// daemon's configuration channel, so the old loopback path answers 404 instead of serving a second
// settings store.
func TestTheDesktopSettingsEndpointIsGone(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "http://127.0.0.1:6777/_byspace/desktop/settings", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Host = "127.0.0.1:6777"
		req.Header.Set("Origin", "http://127.0.0.1:6777")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s /_byspace/desktop/settings = %d, want 404", method, rec.Code)
		}
	}
}

// A registration the machine refuses leaves the setting where it was: the daemon says why and
// stores nothing, so a door keeps showing what the machine actually does.
func TestStartAtLoginWriteThatTheMachineRefusesIsNotStored(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.SetStartAtLoginApplier(func(bool, func() error) error {
		return errors.New("move BySpace.app to /Applications first")
	})
	ctx, ws := dialUpdateSession(t, srv)

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "daemon.config.set.request",
		"requestId": "req_lifecycle_refused",
		"config":    map[string]any{"startAtLogin": false},
	})
	resp := readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
	if errText, _ := resp["error"].(string); !strings.Contains(errText, "move BySpace.app") {
		t.Fatalf("the daemon answered %+v, want the reason the machine refused", resp)
	}

	if config := readDaemonConfig(t, ctx, ws); config["startAtLogin"] != true {
		t.Fatalf("the refused preference was stored: %+v", config)
	}
}

// A daemon nobody configured reports every lifecycle setting enabled, with a six-hour check
// interval: the defaults live in the daemon, so a door renders them without knowing them.
func TestDaemonConfigReportsLifecycleSettingsEnabledByDefault(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, ws := dialUpdateSession(t, srv)

	config := readDaemonConfig(t, ctx, ws)

	update, _ := config["update"].(map[string]any)
	if update["autoCheck"] != true || update["autoDownload"] != true || update["idleAutoRestart"] != true {
		t.Fatalf("update preferences = %+v, want every preference enabled", update)
	}
	if update["checkIntervalMinutes"] != float64(360) {
		t.Fatalf("check interval = %v, want six hours", update["checkIntervalMinutes"])
	}
	if config["keepAwake"] != "system" {
		t.Fatalf("keep awake = %v, want the system level", config["keepAwake"])
	}
	if config["startAtLogin"] != true {
		t.Fatalf("start at login = %v, want it enabled", config["startAtLogin"])
	}
}

// Starting a daemon applies the start-at-login preference it resolves. A home that never wrote the
// setting gets the registration it reports instead of a default on paper, and a home whose
// configuration turned it off has nothing registered.
func TestStartingTheDaemonAppliesTheResolvedStartAtLogin(t *testing.T) {
	cases := []struct {
		name   string
		stored string
		want   bool
	}{
		{"a home that never wrote the setting", "", true},
		{"a home whose configuration turned it off", `{"version":1,"daemon":{"startAtLogin":false}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.stored != "" {
				if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(tc.stored), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			srv := newIsolatedTestServer(t, home)
			var mu sync.Mutex
			var applied []bool
			srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
				mu.Lock()
				defer mu.Unlock()
				applied = append(applied, enabled)
				return persist()
			})

			if err := srv.ApplyStartAtLogin(); err != nil {
				t.Fatalf("ApplyStartAtLogin: %v", err)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(applied) != 1 || applied[0] != tc.want {
				t.Fatalf("the machine was asked to start at login %v, want once with %v", applied, tc.want)
			}
		})
	}
}

// Start at login is the one registration. The configuration carries no second service block, and
// the daemon advertises no service-install capability, so no door can ask for a registration that
// is not this one.
func TestTheConfigurationCarriesNoSecondRegistrationDoor(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ctx, ws := dialUpdateSession(t, srv)

	config := readDaemonConfig(t, ctx, ws)

	if _, present := config["service"]; present {
		t.Fatalf("the configuration still reports a service registration: %+v", config["service"])
	}
	features, _ := srv.buildServerInfoPayload()["features"].(map[string]any)
	if _, present := features["daemonServiceInstall"]; present {
		t.Fatal("the daemon still advertises that it can install a service")
	}
}
