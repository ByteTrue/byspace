package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// TestProviderCatalogPiHelper is the controlled Pi RPC executable for the catalog tests below.
// It is a real child process speaking the same newline-delimited JSON protocol as Pi, but its
// model, barrier files and launch log come from the owning test.
func TestProviderCatalogPiHelper(t *testing.T) {
	if !slices.Contains(os.Args, "provider-catalog-pi-helper") {
		return
	}
	model := piFixtureModel()
	if logPath := os.Getenv("BYSPACE_PI_FIXTURE_LOG"); logPath != "" {
		if file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = fmt.Fprintln(file, model)
			_ = file.Close()
		}
	}
	block := false
	if blockFile := os.Getenv("BYSPACE_PI_FIXTURE_BLOCK_FILE"); blockFile != "" {
		_, err := os.Stat(blockFile)
		block = err == nil
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID   any    `json:"id"`
			Type string `json:"type"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		if req.Type == "get_available_models" && block {
			if started := os.Getenv("BYSPACE_PI_FIXTURE_STARTED_FILE"); started != "" {
				if err := os.WriteFile(started, []byte(model), 0o600); err != nil {
					os.Exit(3)
				}
			}
			release := os.Getenv("BYSPACE_PI_FIXTURE_RELEASE_FILE")
			for {
				if _, err := os.Stat(release); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		data := map[string]any{}
		switch req.Type {
		case "get_state":
			data = map[string]any{
				"sessionId": "sess_fixture", "thinkingLevel": "medium",
				"isStreaming": false, "isCompacting": false, "messageCount": 0, "pendingMessageCount": 0,
			}
		case "get_available_models":
			data["models"] = []any{map[string]any{"provider": "fixture", "id": model, "name": model}}
		case "get_commands":
			data["commands"] = []any{}
		}
		response := map[string]any{
			"type": "response", "id": req.ID, "command": req.Type, "success": true, "data": data,
		}
		if err := json.NewEncoder(os.Stdout).Encode(response); err != nil {
			os.Exit(4)
		}
	}
	os.Exit(0)
}

func piFixtureModel() string {
	if modelFile := os.Getenv("BYSPACE_PI_FIXTURE_MODEL_FILE"); modelFile != "" {
		if data, err := os.ReadFile(modelFile); err == nil {
			if model := strings.TrimSpace(string(data)); model != "" {
				return model
			}
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "cwd"
	}
	return filepath.Base(cwd)
}

func newPiCatalogFixtureServer(t *testing.T, env map[string]any) *Server {
	t.Helper()
	home := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixtureEnv := map[string]any{}
	for key, value := range env {
		fixtureEnv[key] = value
	}
	config := map[string]any{"providers": map[string]any{"pi": map[string]any{
		"enabled": true,
		"command": []any{executable, "-test.run=^TestProviderCatalogPiHelper$", "--", "provider-catalog-pi-helper"},
		"env":     fixtureEnv,
	}}}
	if _, err := store.New(home).SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func writePiFixtureModel(t *testing.T, path, model string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(model), 0o600); err != nil {
		t.Fatal(err)
	}
}

func providerCatalogModelsFor(t *testing.T, catalog *providerCatalog, providerID string) []sdk.CatalogModel {
	t.Helper()
	if catalog == nil {
		t.Fatalf("provider catalog is nil")
	}
	for _, entry := range catalog.entries {
		if entry["provider"] != providerID {
			continue
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		return models
	}
	t.Fatalf("provider catalog has no %q entry", providerID)
	return nil
}

func TestProviderCatalogRefreshReplacesStalePiModels(t *testing.T) {
	modelFile := filepath.Join(t.TempDir(), "model")
	writePiFixtureModel(t, modelFile, "old")
	srv := newPiCatalogFixtureServer(t, map[string]any{"BYSPACE_PI_FIXTURE_MODEL_FILE": modelFile})
	cfg := srv.store.LoadDaemonConfig()

	initial, current := srv.rebuildProviderCatalogFor(t.Context(), cfg, "", []string{"pi"})
	if !current || initial == nil {
		t.Fatal("initial Pi catalog build did not commit")
	}
	if models := providerCatalogModelsFor(t, initial, "pi"); len(models) != 1 || models[0].ID != "fixture/old" {
		t.Fatalf("initial Pi models = %#v, want fixture/old", models)
	}
	initialHash := initial.hash

	writePiFixtureModel(t, modelFile, "new")
	srv.refreshBackgroundProviderCatalog(t.Context(), "pi")

	refreshed := srv.cachedProviderCatalog("")
	if refreshed == nil || refreshed != srv.providerCatalogOrBuild("") {
		t.Fatalf("refresh did not publish the cached Pi catalog: %#v", refreshed)
	}
	if models := providerCatalogModelsFor(t, refreshed, "pi"); len(models) != 1 || models[0].ID != "fixture/new" {
		t.Fatalf("refreshed Pi models = %#v, want fixture/new", models)
	}
	if refreshed.hash == initialHash {
		t.Fatalf("refreshed snapshot kept stale hash %q after its models changed", refreshed.hash)
	}
}

func TestProviderSnapshotTagTracksProviderCatalogVersion(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	first := catalogFromEntries([]map[string]any{{
		"provider": "pi", "status": "ready",
		"models": []sdk.CatalogModel{{ID: "fixture/one", Provider: "pi"}},
	}})
	second := catalogFromEntries([]map[string]any{{
		"provider": "pi", "status": "ready",
		"models": []sdk.CatalogModel{{ID: "fixture/two", Provider: "pi"}},
	}})
	if first.hash == second.hash {
		t.Fatal("fixture snapshots unexpectedly share a hash")
	}
	srv.storeProviderCatalog("", first)
	if tag := srv.providerSnapshotTag(); tag != first.hash {
		t.Fatalf("snapshot tag = %q, want provider catalog hash %q", tag, first.hash)
	}
	srv.storeProviderCatalog("", second)
	if tag := srv.providerSnapshotTag(); tag != second.hash {
		t.Fatalf("snapshot tag after refresh = %q, want provider catalog hash %q", tag, second.hash)
	}
}

func TestProviderCatalogCanceledPiRefreshPreservesLastGood(t *testing.T) {
	dir := t.TempDir()
	modelFile := filepath.Join(dir, "model")
	blockFile := filepath.Join(dir, "block")
	startedFile := filepath.Join(dir, "started")
	releaseFile := filepath.Join(dir, "release")
	writePiFixtureModel(t, modelFile, "old")
	srv := newPiCatalogFixtureServer(t, map[string]any{
		"BYSPACE_PI_FIXTURE_MODEL_FILE":   modelFile,
		"BYSPACE_PI_FIXTURE_BLOCK_FILE":   blockFile,
		"BYSPACE_PI_FIXTURE_STARTED_FILE": startedFile,
		"BYSPACE_PI_FIXTURE_RELEASE_FILE": releaseFile,
	})
	t.Cleanup(func() {
		_ = os.Remove(blockFile)
		_ = os.WriteFile(releaseFile, []byte("release"), 0o600)
	})
	cfg := srv.store.LoadDaemonConfig()
	initial, current := srv.rebuildProviderCatalogFor(t.Context(), cfg, "", []string{"pi"})
	if !current || initial == nil {
		t.Fatal("initial Pi catalog build did not commit")
	}
	if models := providerCatalogModelsFor(t, initial, "pi"); len(models) != 1 || models[0].ID != "fixture/old" {
		t.Fatalf("initial Pi models = %#v, want fixture/old", models)
	}

	writePiFixtureModel(t, modelFile, "new")
	if err := os.WriteFile(blockFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	canceledDone := make(chan bool, 1)
	go func() {
		_, current := srv.rebuildProviderCatalogFor(ctx, cfg, "", []string{"pi"})
		canceledDone <- current
	}()
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	}, "blocked Pi refresh probe")
	cancel()
	select {
	case current := <-canceledDone:
		if current {
			t.Fatal("canceled Pi refresh committed a fallback or partial catalog")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled Pi refresh did not return")
	}
	if cached := srv.cachedProviderCatalog(""); cached != initial {
		t.Fatalf("canceled refresh replaced last-good snapshot: %#v", cached)
	}
	if models := providerCatalogModelsFor(t, srv.cachedProviderCatalog(""), "pi"); len(models) != 1 || models[0].ID != "fixture/old" {
		t.Fatalf("last-good Pi models after cancel = %#v, want fixture/old", models)
	}

	// Unblock the canceled helper process (if its tree has not been reaped yet) and retry.
	if err := os.Remove(blockFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(releaseFile, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}
	refreshed, current := srv.rebuildProviderCatalogFor(t.Context(), cfg, "", []string{"pi"})
	if !current || refreshed == nil {
		t.Fatal("Pi catalog did not recover after canceled refresh")
	}
	if models := providerCatalogModelsFor(t, refreshed, "pi"); len(models) != 1 || models[0].ID != "fixture/new" {
		t.Fatalf("recovered Pi models = %#v, want fixture/new", models)
	}
	if refreshed.hash == initial.hash {
		t.Fatalf("recovered snapshot kept stale hash %q", refreshed.hash)
	}
	if tag := srv.providerSnapshotTag(); tag != refreshed.hash {
		t.Fatalf("snapshot tag = %q, want recovered hash %q", tag, refreshed.hash)
	}
}

func TestProviderCatalogPiSnapshotsFollowCwdAcrossScopes(t *testing.T) {
	root := t.TempDir()
	projectA := filepath.Join(root, "project-a")
	projectB := filepath.Join(root, "project-b")
	for _, dir := range []string{projectA, projectB} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	hostCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"":       "fixture/" + filepath.Base(hostCwd),
		projectA: "fixture/project-a",
		projectB: "fixture/project-b",
	}
	srv := newPiCatalogFixtureServer(t, nil)
	cfg := srv.store.LoadDaemonConfig()
	for _, cwd := range []string{projectA, projectB, "", projectA} {
		catalog, current := srv.rebuildProviderCatalogFor(t.Context(), cfg, cwd, []string{"pi"})
		if !current || catalog == nil {
			t.Fatalf("Pi catalog build for %q did not commit", cwd)
		}
		if models := providerCatalogModelsFor(t, catalog, "pi"); len(models) != 1 || models[0].ID != want[cwd] {
			t.Fatalf("snapshot models for %q = %#v, want %s", cwd, models, want[cwd])
		}
		if catalog.hash != catalogFromEntries(catalog.entries).hash {
			t.Fatalf("snapshot for %q carries a version unrelated to its entries", cwd)
		}
		if tag := srv.providerSnapshotTag(); cwd == "" && tag != catalog.hash {
			t.Fatalf("host snapshot tag = %q, want %q", tag, catalog.hash)
		}
	}
	for _, cwd := range []string{projectA, "", projectB, projectA} {
		catalog := srv.providerCatalogOrBuild(cwd)
		if catalog == nil || catalog != srv.cachedProviderCatalog(cwd) {
			t.Fatalf("cached catalog for %q = %#v", cwd, catalog)
		}
		if models := providerCatalogModelsFor(t, catalog, "pi"); len(models) != 1 || models[0].ID != want[cwd] {
			t.Fatalf("switched snapshot models for %q = %#v, want %s", cwd, models, want[cwd])
		}
		full := catalog.payload("full", cwd, false)
		notModified := catalog.payload("same", cwd, true)
		if full["snapshotHash"] != catalog.hash || notModified["snapshotHash"] != catalog.hash {
			t.Fatalf("payload versions for %q disagree with snapshot hash %q", cwd, catalog.hash)
		}
		models := srv.discoveredModels(t.Context(), "pi", cwd)
		if len(models) != 1 || models[0].ID != want[cwd] {
			t.Fatalf("live Pi models after switching to %q = %#v, want %s", cwd, models, want[cwd])
		}
	}
}

func TestProviderCatalogRefreshIsNotOverwrittenByPreviousPiProbe(t *testing.T) {
	dir := t.TempDir()
	modelFile := filepath.Join(dir, "model")
	blockFile := filepath.Join(dir, "block")
	startedFile := filepath.Join(dir, "started")
	releaseFile := filepath.Join(dir, "release")
	writePiFixtureModel(t, modelFile, "old")
	srv := newPiCatalogFixtureServer(t, map[string]any{
		"BYSPACE_PI_FIXTURE_MODEL_FILE":   modelFile,
		"BYSPACE_PI_FIXTURE_BLOCK_FILE":   blockFile,
		"BYSPACE_PI_FIXTURE_STARTED_FILE": startedFile,
		"BYSPACE_PI_FIXTURE_RELEASE_FILE": releaseFile,
	})
	t.Cleanup(func() {
		_ = os.Remove(blockFile)
		_ = os.WriteFile(releaseFile, []byte("release"), 0o600)
	})
	if err := os.WriteFile(blockFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	oldDone := make(chan []sdk.CatalogModel, 1)
	go func() {
		oldDone <- srv.discoveredModels(context.Background(), "pi", "")
	}()
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(startedFile)
		return err == nil
	}, "old Pi probe to start")

	if err := os.Remove(blockFile); err != nil {
		t.Fatal(err)
	}
	writePiFixtureModel(t, modelFile, "new")
	srv.refreshBackgroundProviderCatalog(t.Context(), "pi")
	refreshed := srv.cachedProviderCatalog("")
	if refreshed == nil {
		t.Fatal("background Pi refresh did not commit")
	}
	if models := providerCatalogModelsFor(t, refreshed, "pi"); len(models) != 1 || models[0].ID != "fixture/new" {
		t.Fatalf("refreshed Pi models = %#v, want fixture/new", models)
	}
	if err := os.WriteFile(releaseFile, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case models := <-oldDone:
		if len(models) != 1 || models[0].ID != "fixture/old" {
			t.Fatalf("old Pi probe = %#v, want the old model before release", models)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("old Pi probe did not finish")
	}

	if models := srv.discoveredModels(t.Context(), "pi", ""); len(models) != 1 || models[0].ID != "fixture/new" {
		t.Fatalf("Pi models after old probe finished = %#v, want fixture/new", models)
	}
	still := srv.providerCatalogOrBuild("")
	if models := providerCatalogModelsFor(t, still, "pi"); len(models) != 1 || models[0].ID != "fixture/new" {
		t.Fatalf("snapshot after old probe finished = %#v, want fixture/new", models)
	}
	if tag := srv.providerSnapshotTag(); tag != refreshed.hash {
		t.Fatalf("snapshot tag = %q, want %q", tag, refreshed.hash)
	}
}

func TestProviderCatalogRefreshKeepsPiSnapshotAndModelsAligned(t *testing.T) {
	modelFile := filepath.Join(t.TempDir(), "model")
	writePiFixtureModel(t, modelFile, "old")
	srv := newPiCatalogFixtureServer(t, map[string]any{"BYSPACE_PI_FIXTURE_MODEL_FILE": modelFile})
	cfg := srv.store.LoadDaemonConfig()
	initial, current := srv.rebuildProviderCatalogFor(t.Context(), cfg, "", []string{"pi"})
	if !current || initial == nil {
		t.Fatal("initial Pi catalog build did not commit")
	}
	oldHash := initial.hash
	writePiFixtureModel(t, modelFile, "new")

	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "provider.snapshot.refresh.request", "requestId": "refresh",
		"providers": []any{"pi"}, "cwd": "",
	}))
	cached := srv.cachedProviderCatalog("")
	if cached == nil || cached.hash == oldHash {
		t.Fatalf("refresh left stale snapshot: %#v", cached)
	}
	if models := providerCatalogModelsFor(t, cached, "pi"); len(models) != 1 || models[0].ID != "fixture/new" {
		t.Fatalf("refreshed snapshot models = %#v, want fixture/new", models)
	}

	sink = &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "provider.snapshot.get.request", "requestId": "snapshot",
		"cwd": "", "ifNoneMatch": oldHash,
	}))
	snapshot := lastSessionPayload[struct {
		SnapshotHash string `json:"snapshotHash"`
		NotModified  bool   `json:"notModified"`
		Entries      []struct {
			Provider string             `json:"provider"`
			Models   []sdk.CatalogModel `json:"models"`
		} `json:"entries"`
	}](t, sink, "provider.snapshot.get.response")
	if snapshot.NotModified || snapshot.SnapshotHash != cached.hash {
		t.Fatalf("snapshot response = hash %q notModified %t, want %q", snapshot.SnapshotHash, snapshot.NotModified, cached.hash)
	}
	foundPi := false
	for _, entry := range snapshot.Entries {
		if entry.Provider != "pi" {
			continue
		}
		foundPi = true
		if len(entry.Models) != 1 || entry.Models[0].ID != "fixture/new" {
			t.Fatalf("snapshot Pi models = %#v, want fixture/new", entry.Models)
		}
	}
	if !foundPi {
		t.Fatalf("snapshot has no Pi entry: %#v", snapshot.Entries)
	}

	sink = &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "provider.models.list.request", "requestId": "models",
		"provider": "pi", "cwd": "",
	}))
	listed := lastSessionPayload[struct {
		Error  any                `json:"error"`
		Models []sdk.CatalogModel `json:"models"`
	}](t, sink, "provider.models.list.response")
	if listed.Error != nil || len(listed.Models) != 1 || listed.Models[0].ID != "fixture/new" {
		t.Fatalf("listed Pi models = %#v error=%v, want fixture/new", listed.Models, listed.Error)
	}
}

func TestProviderCatalogSourceHasNoDuplicatePiCache(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var duplicates []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			ident, ok := node.(*ast.Ident)
			if ok && strings.HasPrefix(ident.Name, "cachedPi") {
				duplicates = append(duplicates, fset.Position(ident.Pos()).String()+" "+ident.Name)
			}
			return true
		})
	}
	if len(duplicates) > 0 {
		t.Fatalf("providerCatalog must own Pi snapshot caching; duplicate identifiers: %s", strings.Join(duplicates, ", "))
	}
}
