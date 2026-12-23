package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestCatalogPauseOnlyBlocksTheCheckoutBeingRemoved(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	root := filepath.Join(srv.worktreesBaseDir(), "repo", "branch")
	nested := filepath.Join(root, "nested")
	sibling := filepath.Join(srv.worktreesBaseDir(), "repo", "other")
	ctx, finished := srv.beginCheckoutProbe(t.Context(), nested)
	if finished == nil {
		t.Fatal("probe unexpectedly blocked")
	}
	other, release := srv.beginCheckoutProbe(t.Context(), sibling)
	if release == nil {
		t.Fatal("sibling unexpectedly blocked")
	}
	defer release()
	done := make(chan func(), 1)
	go func() {
		resume, err := srv.pauseCheckoutProbes(t.Context(), root)
		if err != nil {
			t.Error(err)
		}
		done <- resume
	}()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("nested probe did not observe cancellation")
	}
	if other.Err() != nil {
		t.Fatal("interrupted another checkout")
	}
	if _, started := srv.beginCheckoutProbe(t.Context(), root); started != nil {
		started()
		t.Error("new probe started while draining")
	}
	select {
	case resume := <-done:
		resume()
		t.Fatal("pause returned before probe finished")
	default:
	}
	finished()
	resume := <-done
	if _, started := srv.beginCheckoutProbe(t.Context(), nested); started != nil {
		started()
		t.Error("new probe started during removal")
	}
	resume()
	if _, started := srv.beginCheckoutProbe(t.Context(), nested); started == nil {
		t.Fatal("catalog remained blocked after release")
	} else {
		started()
	}
}

func TestArchiveWaitsForCheckoutCatalogProcesses(t *testing.T) {
	tmp := t.TempDir()
	command := filepath.Join(tmp, "catalog-reader")
	started := filepath.Join(tmp, "started")
	stopped := filepath.Join(tmp, "stopped")
	script := fmt.Sprintf("#!/bin/sh\n[ -f marker ] || exit 0\n: > '%s'\nwhile read line; do :; done\n: > '%s'\n", started, stopped)
	if runtime.GOOS == "windows" {
		command += ".cmd"
		script = fmt.Sprintf("@echo off\r\nif not exist marker exit /b 0\r\necho started>\"%s\"\r\nmore >nul\r\necho stopped>\"%s\"\r\n", started, stopped)
	}
	if err := os.WriteFile(command, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: command}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	root := createTestWorktree(t, srv)
	_, ws, err := srv.ensureWorkspaceForCwd(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "marker"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !srv.startProviderCatalogBuild(root) {
		t.Fatal("could not start checkout probe")
	}
	waitForCondition(t, 5*time.Second, func() bool { return hasFile(started) }, "probe started")
	srv.deleteOwnedWorktree = func(ctx context.Context, repo, path string, guard func() error) error {
		if !hasFile(stopped) {
			return errors.New("checkout still held by catalog reader")
		}
		return guard()
	}
	sink := &recordingSink{}
	srv.handleWorkspaceMutation(t.Context(), sink, archiveOperation, []byte(fmt.Sprintf(`{"requestId":"archive","workspaceId":%q,"force":true}`, ws.WorkspaceID)))()
	if result := decodeLastSessionPayload(t, sink, "archive_workspace_response"); result["error"] != nil || result["directoryLeftBehind"] != nil {
		t.Fatalf("catalog shutdown: %v", result)
	}
}

// A background models probe can attach a persistent OpenCode service and
// its MCP servers to the caller's cwd, even without an OpenCode session.
func TestOpenCodeDiscoveryAvoidsPinningPlainManagedWorktrees(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	root := createTestWorktree(t, srv)
	dir := filepath.Join(root, "pkg")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(t.TempDir(), "probe")
	script := "#!/bin/sh\nif [ -f managed-test ]; then echo fixture/local; else echo fixture/host; fi\n"
	if runtime.GOOS == "windows" {
		command += ".cmd"
		script = "@echo off\r\nif exist managed-test (echo fixture/local) else (echo fixture/host)\r\n"
	}
	if err := os.WriteFile(command, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "managed-test"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	srv.store.SaveDaemonConfig(map[string]any{"agents": map[string]any{"providers": map[string]any{"opencode": map[string]any{"command": []any{command}}}}})
	check := func(want string) {
		t.Helper()
		models := srv.discoveredModels(t.Context(), "opencode", dir)
		if len(models) != 1 || models[0].ID != want {
			t.Fatalf("models=%v, want %s", models, want)
		}
	}
	check("fixture/host")
	if err := os.WriteFile(filepath.Join(root, "opencode.jsonc"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check("fixture/local")
}

// The snapshot has to be a read, not a probe. Building one runs every provider CLI, and a client
// that waited for that probe could submit a new-workspace form while the selected provider was
// still unknown — the form then failed with "Select a model" even though the catalog was one round
// trip away.
func TestProviderCatalogServesRepeatRequestsFromCache(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	first := srv.providerCatalogOrBuild("")
	if first == nil || len(first.entries) == 0 {
		t.Fatalf("expected a populated catalog, got %#v", first)
	}
	second := srv.providerCatalogOrBuild("")
	if second != first {
		t.Fatalf("second request rebuilt the catalog instead of reading the cache")
	}
	if second.hash == "" {
		t.Fatalf("catalog hash is empty")
	}
}

// A cold read must not run provider CLIs. `opencode models` takes seconds, and waiting for it made
// the app paint an empty provider list — the metadata model picker then opened on the provider
// step and never reached a model.
func TestProviderCatalogColdReadSkipsProbes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	tmp := t.TempDir()
	slowPi := filepath.Join(tmp, "slow-pi.sh")
	probeStarted := filepath.Join(tmp, "probe-started")
	releaseProbe := filepath.Join(tmp, "release-probe")
	if err := os.WriteFile(slowPi, []byte(fmt.Sprintf("#!/bin/sh\n: > '%s'\nwhile [ ! -f '%s' ]; do sleep 0.02; done\n", probeStarted, releaseProbe)), 0o755); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: slowPi}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	defer func() {
		if err := os.WriteFile(releaseProbe, []byte("release"), 0o600); err != nil {
			t.Errorf("release provider probe: %v", err)
		}
	}()

	readDone := make(chan *providerCatalog, 1)
	go func() { readDone <- srv.providerCatalogOrBuild("") }()
	var catalog *providerCatalog
	select {
	case catalog = <-readDone:
	case <-time.After(10 * time.Second):
		t.Fatal("cold read waited for the blocked provider probe")
	}
	if catalog == nil || len(catalog.entries) == 0 {
		t.Fatalf("expected a populated catalog, got %#v", catalog)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(probeStarted); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background provider probe did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if srv.cachedProviderCatalog("") != catalog {
		t.Fatal("blocked provider probe replaced the cold-read catalog before it completed")
	}
	if err := os.WriteFile(releaseProbe, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The probing build replaces the placeholder once the CLI answers.
	deadline = time.Now().Add(providerCatalogProbeWait)
	for srv.cachedProviderCatalog("") == catalog && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.cachedProviderCatalog("") == catalog {
		t.Fatal("background build never replaced the spec-only catalog")
	}
}

// A rebuild must be able to replace the cached catalog, otherwise a providers edit would never
// reach a client that asks for the snapshot again.
func TestStoreProviderCatalogReplacesCachedValue(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{{"provider": "one"}}, hash: "psh_one"})
	srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{{"provider": "two"}}, hash: "psh_two"})
	cached := srv.cachedProviderCatalog("")
	if cached == nil || cached.hash != "psh_two" {
		t.Fatalf("expected the newest catalog to win, got %#v", cached)
	}
}

// notModified must still carry the hash, because the client keeps its cached body and needs to
// know which catalog the daemon considers current.
func TestProviderCatalogPayloadNotModifiedKeepsHash(t *testing.T) {
	catalog := &providerCatalog{
		entries:     []map[string]any{{"provider": "mock"}},
		hash:        "psh_abc",
		fetchedAt:   map[string]string{"mock": "2024-01-01T00:00:00Z"},
		generatedAt: "2024-01-01T00:00:01Z",
		compact:     map[string]any{},
	}
	payload := catalog.payload("req_1", "", true)
	if payload["notModified"] != true {
		t.Fatalf("expected notModified, got %#v", payload["notModified"])
	}
	if payload["snapshotHash"] != "psh_abc" {
		t.Fatalf("notModified dropped the hash: %#v", payload["snapshotHash"])
	}
	if entries, ok := payload["entries"].([]any); !ok || len(entries) != 0 {
		t.Fatalf("notModified must send an empty entries array, got %#v", payload["entries"])
	}
	if _, present := payload["cwd"]; present {
		t.Fatalf("cwd must be omitted when empty, not sent as null")
	}

	full := catalog.payload("req_2", "/tmp/project", false)
	if full["cwd"] != "/tmp/project" {
		t.Fatalf("expected cwd in the payload, got %#v", full["cwd"])
	}
	if full["snapshotHash"] != "psh_abc" || full["entries"] == nil {
		t.Fatalf("full payload lost catalog fields: %#v", full)
	}
}

// A workspace catalog is its own scope. The same provider can look available in one checkout and
// unavailable in another, and a host-wide refresh must not answer a workspace read — the app keys
// its cached snapshot by cwd for exactly this reason.
func TestProviderCatalogScopesByCwd(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	project := t.TempDir()
	srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{{"provider": "host"}}, hash: "psh_host"})
	srv.storeProviderCatalog(project, &providerCatalog{entries: []map[string]any{{"provider": "project"}}, hash: "psh_project"})

	if cached := srv.cachedProviderCatalog(""); cached == nil || cached.hash != "psh_host" {
		t.Fatalf("host scope was overwritten: %#v", cached)
	}
	if cached := srv.cachedProviderCatalog(project); cached == nil || cached.hash != "psh_project" {
		t.Fatalf("project scope missing: %#v", cached)
	}

	// Dropping one scope leaves the other alone, so a narrowed refresh cannot invalidate the rest.
	srv.storeProviderCatalog(project, nil)
	if cached := srv.cachedProviderCatalog(project); cached != nil {
		t.Fatalf("project scope survived a drop: %#v", cached)
	}
	if cached := srv.cachedProviderCatalog(""); cached == nil || cached.hash != "psh_host" {
		t.Fatalf("dropping the project scope also cleared the host one: %#v", cached)
	}
}

// Builds overlap whenever a providers edit lands during one. The build that started first must not
// win by finishing last: it was probed from the config before the edit, and caching and
// broadcasting it put back a provider list without the provider just added (an e2e caught the
// added provider's row vanishing half a second after it appeared).
func TestProviderCatalogBuildsGenericACPRuntimeMetadata(t *testing.T) {
	executable := "/bin/sh"
	if runtime.GOOS == "windows" {
		executable = "cmd.exe"
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	catalog := srv.buildCatalog(map[string]any{"providers": map[string]any{
		"fake": map[string]any{"extends": "acp", "command": []any{executable}},
	}}, func(providerID string) providers.ProviderCatalog {
		if providerID != "fake" {
			return providers.ProviderCatalog{}
		}
		return providers.ProviderCatalog{
			Models: []sdk.CatalogModel{{ID: "native", Label: "Native"}},
			Modes:  []providers.ModeDefinition{{ID: "native-mode", Label: "Native mode"}},
		}
	})
	for _, entry := range catalog.entries {
		if entry["provider"] != "fake" {
			continue
		}
		models := entry["models"].([]sdk.CatalogModel)
		modes := entry["modes"].([]providers.ModeDefinition)
		if len(models) != 1 || models[0].ID != "native" || len(modes) != 1 || modes[0].ID != "native-mode" {
			t.Fatalf("runtime ACP metadata missing from server catalog: %#v", entry)
		}
		return
	}
	t.Fatal("generic ACP provider missing from server catalog")
}

func TestProviderCatalogDropsBuildsOvertakenByNewerOnes(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	// The startup prebuild runs in the background; let it land so it cannot race this test.
	srv.providerCatalogOrBuild("")

	older := srv.beginProviderCatalogBuild()
	newer := srv.beginProviderCatalogBuild()
	if !srv.commitProviderCatalog("", newer, &providerCatalog{hash: "psh_newer"}) {
		t.Fatal("the newest build was rejected")
	}
	if srv.commitProviderCatalog("", older, &providerCatalog{hash: "psh_older"}) {
		t.Fatal("a build that finished after a newer one replaced it")
	}
	if cached := srv.cachedProviderCatalog(""); cached == nil || cached.hash != "psh_newer" {
		t.Fatalf("expected the newer catalog to stay cached, got %#v", cached)
	}

	// Scopes are independent: a workspace build is not stale because of a host one.
	project := t.TempDir()
	if !srv.commitProviderCatalog(project, older, &providerCatalog{hash: "psh_project"}) {
		t.Fatal("a workspace build was rejected because of a newer host build")
	}

	// A providers edit makes every running build stale, even one that would be the newest.
	running := srv.beginProviderCatalogBuild()
	srv.invalidateProviderCatalogs()
	if srv.commitProviderCatalog("", running, &providerCatalog{hash: "psh_before_edit"}) {
		t.Fatal("a build started before a providers edit was cached after it")
	}
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), &providerCatalog{hash: "psh_after_edit"}) {
		t.Fatal("a build started after the edit was rejected")
	}
}

func TestFullProviderRefreshKeepsLastSuccessfulModelsOnError(t *testing.T) {
	prior := &providerCatalog{entries: []map[string]any{{
		"provider": "codex", "status": "ready",
		"models":    []sdk.CatalogModel{{ID: "old/model", Provider: "codex"}},
		"modes":     []providers.ModeDefinition{{ID: "old-mode", Label: "Old"}},
		"fetchedAt": "2025-01-01T00:00:00Z",
	}}}
	refreshed := &providerCatalog{generatedAt: "2025-02-01T00:00:00Z", entries: []map[string]any{{
		"provider": "codex", "status": "error", "error": "login required",
		"models": []sdk.CatalogModel{{ID: "static/model", Provider: "codex"}},
	}}}

	merged := preserveFailedProviderCatalogEntries(prior, refreshed)
	entry := merged.entries[0]
	models := entry["models"].([]sdk.CatalogModel)
	modes := entry["modes"].([]providers.ModeDefinition)
	if entry["error"] != "login required" || len(models) != 1 || models[0].ID != "old/model" || len(modes) != 1 || modes[0].ID != "old-mode" {
		t.Fatalf("full failed refresh did not preserve usable catalog data: %#v", entry)
	}
}

func TestTargetedProviderRefreshKeepsLastSuccessfulModelsAndTimestampOnError(t *testing.T) {
	prior := &providerCatalog{entries: []map[string]any{
		{"provider": "codex", "status": "ready", "models": []sdk.CatalogModel{{ID: "old/model", Label: "Old", Provider: "codex"}}, "fetchedAt": "2025-01-01T00:00:00Z"},
		{"provider": "pi", "status": "ready", "models": []sdk.CatalogModel{{ID: "pi/model", Label: "Pi", Provider: "pi"}}, "fetchedAt": "2025-01-01T00:00:00Z"},
	}}
	refreshed := &providerCatalog{generatedAt: "2025-02-01T00:00:00Z", entries: []map[string]any{
		{"provider": "codex", "status": "error", "error": "login required", "models": []sdk.CatalogModel{{ID: "static/model", Provider: "codex"}}, "fetchedAt": "2025-02-01T00:00:00Z"},
		{"provider": "pi", "status": "ready", "models": []sdk.CatalogModel{{ID: "wrong/model", Provider: "pi"}}},
	}}
	merged := mergeProviderCatalogEntries(prior, refreshed, []string{"codex"})
	for _, entry := range merged.entries {
		switch entry["provider"] {
		case "codex":
			models := entry["models"].([]sdk.CatalogModel)
			if entry["error"] != "login required" || len(models) != 1 || models[0].ID != "old/model" || entry["fetchedAt"] != "2025-01-01T00:00:00Z" {
				t.Fatalf("failed refresh did not preserve usable success: %#v", entry)
			}
		case "pi":
			models := entry["models"].([]sdk.CatalogModel)
			if len(models) != 1 || models[0].ID != "pi/model" {
				t.Fatalf("unrequested Provider changed: %#v", entry)
			}
		}
	}
}
