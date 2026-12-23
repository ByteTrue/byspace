package tray

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestOrdinaryTrayFixturesDoNotProbeOrServeHostProviders(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	t.Run("host settings", func(t *testing.T) {
		startTrayHost(t, t.TempDir())
	})
	t.Run("control channel", TestTrayRestartAndQuitReachTheDaemonControlChannel)
	assertNoProbes()
}

// trayHostConfig asks the daemon this process serves for its configuration, the way the web
// settings do, and returns the configuration block.
func trayHostConfig(t *testing.T, addr string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws://"+addr+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"gui_settings","clientType":"browser","protocolVersion":1}`)); err != nil {
		t.Fatal(err)
	}
	for {
		frame, err := readSessionFrame(ctx, ws)
		if err != nil {
			t.Fatal(err)
		}
		if frame.Type == "status" && statusOf(frame.Payload) == "server_info" {
			break
		}
	}
	request, err := json.Marshal(map[string]any{
		"type":    "session",
		"message": map[string]any{"type": "get_daemon_config_request", "requestId": "req_tray_host_config"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, request); err != nil {
		t.Fatal(err)
	}
	for {
		frame, err := readSessionFrame(ctx, ws)
		if err != nil {
			t.Fatal(err)
		}
		if frame.Type != "get_daemon_config_response" {
			continue
		}
		var payload struct {
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(frame.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Config == nil {
			t.Fatal("the daemon's answer carried no configuration")
		}
		return payload.Config
	}
}

// startTrayHost starts the daemon the tray is drawn on top of, and returns the address it serves.
func startTrayHost(t *testing.T, homeDir string) string {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := server.New(server.Options{HomeDir: homeDir, Version: "0.0.0-test", PiCommand: providerfixture.Configure(t, homeDir, "")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	return strings.TrimPrefix(host.URL, "http://")
}

// The tray host writes no settings file of its own: starting it leaves the home without one.
func TestTrayHostWritesNoSettingsFile(t *testing.T) {
	homeDir := t.TempDir()

	startTrayHost(t, homeDir)

	if _, err := os.Stat(filepath.Join(homeDir, "desktop.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the tray host wrote a settings file of its own: %v", err)
	}
}

// The tray host reads its lifecycle settings from the daemon configuration, the one channel every
// door writes. A desktop settings file left in the home is ignored rather than read or migrated,
// and it stays exactly where it was.
func TestTrayHostReadsLifecycleSettingsFromTheDaemonConfiguration(t *testing.T) {
	homeDir := t.TempDir()
	legacy := filepath.Join(homeDir, "desktop.json")
	contents := []byte(`{"keepAwake":"off","noAutoUpdate":true,"updateEvery":60}`)
	if err := os.WriteFile(legacy, contents, 0o600); err != nil {
		t.Fatal(err)
	}

	config := trayHostConfig(t, startTrayHost(t, homeDir))

	update, _ := config["update"].(map[string]any)
	if update["autoCheck"] != true || update["autoDownload"] != true || update["idleAutoRestart"] != true {
		t.Fatalf("update preferences = %+v, want the daemon's defaults rather than the file's", update)
	}
	if update["checkIntervalMinutes"] != float64(360) {
		t.Fatalf("check interval = %v, want the daemon's six hours rather than the file's", update["checkIntervalMinutes"])
	}
	if config["keepAwake"] != "system" || config["startAtLogin"] != true {
		t.Fatalf("the tray host read the desktop settings file: %+v", config)
	}

	after, err := os.ReadFile(legacy)
	if err != nil || !bytes.Equal(after, contents) {
		t.Fatalf("the ignored file was changed: %v, %q", err, after)
	}
}
