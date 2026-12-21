package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/codexfixture"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
	"github.com/ByteTrue/byspace/internal/webui"
)

// TestCodexIdentityBrowserProof is opt-in: do not run it without browser authorization.
// Set BYSPACE_CODEX_PROOF_MANIFEST to an absolute output path in this checkout and
// BYSPACE_CODEX_PROOF_WEB to the absolute built web/dist directory. The manifest
// gives the loopback URL, workspace and request captures. Creating its stopFile
// ends the fixture. No daemon executable, provider CLI or personal home is used.
func TestCodexIdentityBrowserProof(t *testing.T) {
	manifestPath := os.Getenv("BYSPACE_CODEX_PROOF_MANIFEST")
	if manifestPath == "" {
		t.Skip("browser proof requires separate authorization")
	}
	webPath := os.Getenv("BYSPACE_CODEX_PROOF_WEB")
	if !filepath.IsAbs(manifestPath) || !filepath.IsAbs(webPath) {
		t.Fatal("browser fixture paths must be absolute")
	}
	checkout, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(checkout, manifestPath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		t.Fatal("browser manifest must stay inside this checkout")
	}
	info, err := os.Stat(filepath.Join(webPath, "index.html"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("built web index missing: %v", err)
	}
	ui := webui.NewHandler(webPath)
	if ui == nil {
		t.Fatal("built web assets unavailable")
	}
	noAmbient := providerfixture.InstallSentinels(t)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true, WebUI: ui}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close(); noAmbient() }()
	cwd := t.TempDir()
	rows := []map[string]any{{"id": "work-thread", "modelProvider": "byspace:work-codex", "cwd": cwd, "preview": "Work identity history", "updatedAt": 1900000000}, {"id": "other-thread", "modelProvider": "byspace:other-codex", "cwd": cwd, "preview": "Other identity history", "updatedAt": 1900000001}}
	work := codexfixture.New(t, "byspace:work-codex", rows)
	other := codexfixture.New(t, "byspace:other-codex", rows)
	t.Setenv("WORK_CODEX_COMMAND", work.Command[0])
	t.Setenv("OTHER_CODEX_COMMAND", other.Command[0])
	configs := make(map[string]any)
	for id, peer := range map[string]codexfixture.Peer{"work-codex": work, "other-codex": other} {
		cfg := peer.Config(id)
		cfg["models"] = []any{map[string]any{"id": "org/model", "label": "Fixture model", "isDefault": true}, map[string]any{"id": "org/next", "label": "Fixture next"}}
		configs[id] = cfg
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": configs}); err != nil {
		t.Fatal(err)
	}
	_, workspace, err := srv.ensureWorkspaceForCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(srv)
	defer httpServer.Close()
	stopFile := manifestPath + ".stop"
	if _, err := os.Stat(stopFile); !os.IsNotExist(err) {
		t.Fatal("remove stale browser stop file before starting")
	}
	manifest, err := json.MarshalIndent(map[string]any{"url": httpServer.URL, "workspaceId": workspace.WorkspaceID, "cwd": cwd, "home": home, "workCapture": work.Capture, "otherCapture": other.Capture, "stopFile": stopFile}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifest, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("authorized browser fixture ready; manifest: %s", manifestPath)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if _, err := os.Stat(stopFile); err == nil {
				return
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		case <-t.Context().Done():
			return
		}
	}
}
