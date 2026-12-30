package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/webui"
)

// Opt-in browser fixture. It exposes only a loopback server, temporary home,
// disabled built-ins and a synthetic ACP launcher owned by this test binary.
func TestProviderSettingsBrowserFixture(t *testing.T) {
	dir := os.Getenv("BYSPACE_PROVIDER_BROWSER_DIR")
	if dir == "" {
		t.Skip("opt-in provider browser fixture")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("absolute fixture directory required")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BYSPACE_NODE_ENV", "development")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true, WebUI: webui.NewHandler(filepath.Join(dir, "..", "web", "dist"))}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{exe, "-test.run=^TestCatalogSelectedLauncherHelper$", "--", "catalog-profile"}
	srv.declareProviderCredential("work", "acp", "BYSPACE_FIXTURE_KEY", true, argv)
	_, entry := catalogSelectedLauncherConfig(t, "acp")
	entry["label"] = "Scripted ACP"
	entry["env"].(map[string]any)["BYSPACE_CATALOG_LAUNCH_CWD"] = home
	if err := srv.store.SaveDaemonConfig(map[string]any{
		"providerUpdateChecks": false,
		"providers":            map[string]any{"work": entry, "copilot": map[string]any{"extends": "acp", "label": "Offline inspection", "command": entry["command"], "env": entry["env"]}},
		"agentProfiles":        []any{map[string]any{"id": "sample", "name": "Sample", "provider": "mock", "notes": "Keep this note"}},
	}); err != nil {
		t.Fatal(err)
	}
	host := httptest.NewServer(srv)
	defer host.Close()
	data, _ := json.Marshal(map[string]string{"url": host.URL, "serverId": srv.ServerID()})
	if err := os.WriteFile(filepath.Join(dir, "ready.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.Context().Done():
			return
		case <-tick.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				return
			}
		}
	}
}
