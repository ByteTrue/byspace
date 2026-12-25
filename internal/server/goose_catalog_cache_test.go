package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestProviderCatalogOrBuildRecoversGooseAfterSelectiveInvalidation(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newCoordinatedCatalogServer(t)
	cfg := map[string]any{"providers": map[string]any{
		"goose":  map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex":  map[string]any{"enabled": true},
		"claude": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	initial := catalogFromEntries([]map[string]any{
		{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/old-model", Provider: "codex"}}},
		{"provider": "claude", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "claude/old-model", Provider: "claude"}}},
		{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/stale-model", Provider: "goose"}}},
	})
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), initial) {
		t.Fatal("initial mixed catalog was not committed")
	}
	sink := attachTestBroadcastClient(t, srv)
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var startedOnce sync.Once
	var callsMu sync.Mutex
	calls := map[string]int{}
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		calls[id]++
		callsMu.Unlock()
		if id == "goose" {
			startedOnce.Do(func() { close(started) })
			<-release
		}
		return catalogFromEntries([]map[string]any{{
			"provider": id, "enabled": true, "status": "ready",
			"models": []sdk.CatalogModel{{ID: id + "/fresh-model", Provider: id}},
		}})
	}
	readDone := make(chan *providerCatalog, 1)
	go func() { readDone <- srv.providerCatalogOrBuild("") }()
	var first *providerCatalog
	select {
	case first = <-readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("providerCatalogOrBuild blocked on recovery probe")
	}
	if first == nil {
		t.Fatal("selective invalidation dropped the mixed catalog")
	}
	firstJSON, err := json.Marshal(first.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(firstJSON), "codex/old-model") || !strings.Contains(string(firstJSON), "claude/old-model") {
		t.Fatalf("read dropped unrelated providers: %s", firstJSON)
	}
	if strings.Contains(string(firstJSON), "goose/stale-model") {
		t.Fatalf("read returned the stale Goose model: %s", firstJSON)
	}
	awaitCatalogSignal(t, started)
	callsMu.Lock()
	beforeRelease := map[string]int{"goose": calls["goose"], "codex": calls["codex"], "claude": calls["claude"]}
	callsMu.Unlock()
	if beforeRelease["goose"] != 1 || beforeRelease["codex"] != 0 || beforeRelease["claude"] != 0 {
		t.Fatalf("recovery probed unrelated providers: %v", beforeRelease)
	}
	releaseOnce.Do(func() { close(release) })
	srv.providerCatalogBuildWg.Wait()
	final := srv.providerCatalogOrBuild("")
	if final == nil {
		t.Fatal("recovered catalog is missing")
	}
	finalJSON, err := json.Marshal(final.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalJSON), "goose/fresh-model") || !strings.Contains(string(finalJSON), "codex/old-model") || !strings.Contains(string(finalJSON), "claude/old-model") {
		t.Fatalf("recovered catalog = %s", finalJSON)
	}
	if strings.Contains(string(finalJSON), "goose/stale-model") {
		t.Fatalf("recovered catalog kept the stale Goose model: %s", finalJSON)
	}
	callsMu.Lock()
	afterRelease := map[string]int{"goose": calls["goose"], "codex": calls["codex"], "claude": calls["claude"]}
	callsMu.Unlock()
	if afterRelease["goose"] != 1 || afterRelease["codex"] != 0 || afterRelease["claude"] != 0 {
		t.Fatalf("recovery probed unrelated providers after commit: %v", afterRelease)
	}
	frames := decodeRecordedMessages(t, sink)
	if len(frames) != 1 {
		t.Fatalf("recovery broadcast %d frames, want 1: %v", len(frames), frames)
	}
	announcement := frames[0]["message"].(map[string]any)
	payload := announcement["payload"].(map[string]any)
	if announcement["type"] != "providers_snapshot_update" || payload["snapshotHash"] != final.hash {
		t.Fatalf("recovery broadcast does not reference the recovered catalog: %v", announcement)
	}
}

func TestProviderCatalogUnrelatedRefreshKeepsPendingGooseRecovery(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newCoordinatedCatalogServer(t)
	cfg := map[string]any{"providers": map[string]any{
		"goose": map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	initial := catalogFromEntries([]map[string]any{
		{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/old-model", Provider: "codex"}}},
		{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/stale-model", Provider: "goose"}}},
	})
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), initial) {
		t.Fatal("initial mixed catalog was not committed")
	}
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	var callsMu sync.Mutex
	calls := map[string]int{}
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		calls[id]++
		callsMu.Unlock()
		return catalogFromEntries([]map[string]any{{
			"provider": id, "enabled": true, "status": "ready",
			"models": []sdk.CatalogModel{{ID: id + "/fresh-model", Provider: id}},
		}})
	}
	if _, current := srv.rebuildProviderCatalogFor(context.Background(), srv.store.LoadDaemonConfig(), "", []string{"codex"}); !current {
		t.Fatal("targeted Codex refresh did not commit")
	}
	refreshed := srv.providerCatalogOrBuild("")
	if refreshed == nil {
		t.Fatal("catalog missing after unrelated refresh")
	}
	refreshedJSON, err := json.Marshal(refreshed.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(refreshedJSON), "codex/fresh-model") || strings.Contains(string(refreshedJSON), "goose/stale-model") {
		t.Fatalf("unrelated refresh result = %s", refreshedJSON)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var startedOnce sync.Once
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		calls[id]++
		callsMu.Unlock()
		if id == "goose" {
			startedOnce.Do(func() { close(started) })
			<-release
		}
		return catalogFromEntries([]map[string]any{{
			"provider": id, "enabled": true, "status": "ready",
			"models": []sdk.CatalogModel{{ID: id + "/recovered-model", Provider: id}},
		}})
	}
	readDone := make(chan *providerCatalog, 1)
	go func() { readDone <- srv.providerCatalogOrBuild("") }()
	select {
	case <-readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("read blocked after unrelated refresh")
	}
	awaitCatalogSignal(t, started)
	callsMu.Lock()
	if calls["goose"] != 1 || calls["codex"] != 1 {
		callsMu.Unlock()
		t.Fatalf("recovery calls = %v, want goose=1 codex=1", calls)
	}
	callsMu.Unlock()
	releaseOnce.Do(func() { close(release) })
	srv.providerCatalogBuildWg.Wait()
	final := srv.providerCatalogOrBuild("")
	finalJSON, err := json.Marshal(final.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalJSON), "codex/fresh-model") || !strings.Contains(string(finalJSON), "goose/recovered-model") || strings.Contains(string(finalJSON), "goose/stale-model") {
		t.Fatalf("final catalog after pending Goose recovery = %s", finalJSON)
	}
}

func TestProviderCatalogFailedGooseRecoveryDoesNotReuseStaleModels(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newCoordinatedCatalogServer(t)
	cfg := map[string]any{"providers": map[string]any{
		"goose": map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	initial := catalogFromEntries([]map[string]any{
		{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/old-model", Provider: "codex"}}},
		{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/stale-model", Provider: "goose"}}},
	})
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), initial) {
		t.Fatal("initial catalog was not committed")
	}
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	var callsMu sync.Mutex
	calls := map[string]int{}
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		calls[id]++
		callsMu.Unlock()
		if id == "goose" {
			return catalogFromEntries([]map[string]any{{
				"provider": "goose", "enabled": true, "status": "error", "error": "controlled failure",
			}})
		}
		return catalogFromEntries([]map[string]any{{"provider": id, "enabled": true, "status": "ready"}})
	}
	srv.providerCatalogOrBuild("")
	srv.providerCatalogBuildWg.Wait()
	final := srv.providerCatalogOrBuild("")
	if final == nil {
		t.Fatal("failed Goose recovery discarded the mixed catalog")
	}
	finalJSON, err := json.Marshal(final.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalJSON), "codex/old-model") || strings.Contains(string(finalJSON), "goose/stale-model") {
		t.Fatalf("failed Goose recovery reused stale models: %s", finalJSON)
	}
	if !strings.Contains(string(finalJSON), `"provider":"goose"`) || !strings.Contains(string(finalJSON), "controlled failure") {
		t.Fatalf("failed Goose recovery did not expose the probe failure: %s", finalJSON)
	}
	callsMu.Lock()
	gotGoose, gotCodex := calls["goose"], calls["codex"]
	callsMu.Unlock()
	if gotGoose != 1 || gotCodex != 0 {
		t.Fatalf("failed recovery calls goose=%d codex=%d, want 1 and 0", gotGoose, gotCodex)
	}
}

func TestProviderCatalogStaticSnapshotRecoversGooseAfterMetadataChange(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newCoordinatedCatalogServer(t)
	cfg := map[string]any{"providers": map[string]any{
		"goose":  map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex":  map[string]any{"enabled": true},
		"claude": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	if _, stored := srv.cacheStaticProviderCatalog(""); !stored {
		t.Fatal("static snapshot was not stored")
	}
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var startedOnce sync.Once
	var callsMu sync.Mutex
	calls := map[string]int{}
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		calls[id]++
		callsMu.Unlock()
		if id == "goose" {
			startedOnce.Do(func() { close(started) })
			<-release
		}
		return catalogFromEntries([]map[string]any{{
			"provider": id, "enabled": true, "status": "ready",
			"models": []sdk.CatalogModel{{ID: id + "/fresh-model", Provider: id}},
		}})
	}
	readDone := make(chan *providerCatalog, 1)
	go func() { readDone <- srv.providerCatalogOrBuild("") }()
	var first *providerCatalog
	select {
	case first = <-readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("static snapshot read blocked on recovery probe")
	}
	if first == nil {
		t.Fatal("static snapshot was dropped")
	}
	firstJSON, err := json.Marshal(first.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(firstJSON), `"provider":"codex"`) || !strings.Contains(string(firstJSON), `"provider":"claude"`) {
		t.Fatalf("static snapshot dropped unrelated providers: %s", firstJSON)
	}
	if strings.Contains(string(firstJSON), `"provider":"goose"`) {
		t.Fatalf("static snapshot kept the stale Goose entry: %s", firstJSON)
	}
	awaitCatalogSignal(t, started)
	callsMu.Lock()
	if calls["goose"] != 1 || calls["codex"] != 0 || calls["claude"] != 0 {
		callsMu.Unlock()
		t.Fatalf("static snapshot recovery probed unrelated providers: %v", calls)
	}
	callsMu.Unlock()
	releaseOnce.Do(func() { close(release) })
	srv.providerCatalogBuildWg.Wait()
	final := srv.providerCatalogOrBuild("")
	if final == nil {
		t.Fatal("recovered static scope is missing")
	}
	finalJSON, err := json.Marshal(final.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalJSON), "goose/fresh-model") || !strings.Contains(string(finalJSON), `"provider":"codex"`) || !strings.Contains(string(finalJSON), `"provider":"claude"`) {
		t.Fatalf("static snapshot recovery = %s", finalJSON)
	}
}

func TestProviderCatalogRecoveryRejectsInFlightStaleGooseProbe(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newCoordinatedCatalogServer(t)
	cfg := map[string]any{"providers": map[string]any{
		"goose": map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	initial := catalogFromEntries([]map[string]any{
		{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/old-model", Provider: "codex"}}},
		{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/stale-model", Provider: "goose"}}},
	})
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), initial) {
		t.Fatal("initial catalog was not committed")
	}
	oldStarted := make(chan struct{})
	oldRelease := make(chan struct{})
	newStarted := make(chan struct{})
	newRelease := make(chan struct{})
	var oldOnce, newOnce sync.Once
	defer oldOnce.Do(func() { close(oldRelease) })
	defer newOnce.Do(func() { close(newRelease) })
	var oldStartedOnce, newStartedOnce sync.Once
	var callsMu sync.Mutex
	gooseCalls := 0
	codexCalls := 0
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		if id == "codex" {
			codexCalls++
		} else if id == "goose" {
			gooseCalls++
		}
		call := gooseCalls
		callsMu.Unlock()
		if id == "codex" {
			return catalogFromEntries([]map[string]any{{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/fresh-model", Provider: "codex"}}}})
		}
		if call == 1 {
			oldStartedOnce.Do(func() { close(oldStarted) })
			<-oldRelease
			return catalogFromEntries([]map[string]any{{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/old-probe-model", Provider: "goose"}}}})
		}
		newStartedOnce.Do(func() { close(newStarted) })
		<-newRelease
		return catalogFromEntries([]map[string]any{{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/fresh-model", Provider: "goose"}}}})
	}
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		srv.rebuildProviderCatalogFor(context.Background(), cfg, "", []string{"goose"})
	}()
	awaitCatalogSignal(t, oldStarted)
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := srv.providerCatalogOrBuild("")
	if first == nil {
		t.Fatal("selective invalidation dropped the mixed catalog")
	}
	firstJSON, err := json.Marshal(first.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(firstJSON), "codex/old-model") || strings.Contains(string(firstJSON), "goose/stale-model") {
		t.Fatalf("read during stale in-flight probe = %s", firstJSON)
	}
	oldOnce.Do(func() { close(oldRelease) })
	awaitCatalogSignal(t, oldDone)
	awaitCatalogSignal(t, newStarted)
	mid := srv.cachedProviderCatalog("")
	if mid == nil {
		t.Fatal("catalog disappeared while fresh Goose probe was running")
	}
	midJSON, err := json.Marshal(mid.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(midJSON), "codex/old-model") || strings.Contains(string(midJSON), "goose/old-probe-model") || strings.Contains(string(midJSON), "goose/stale-model") {
		t.Fatalf("stale in-flight Goose result resurrected: %s", midJSON)
	}
	newOnce.Do(func() { close(newRelease) })
	srv.providerCatalogBuildWg.Wait()
	final := srv.providerCatalogOrBuild("")
	if final == nil {
		t.Fatal("recovered catalog is missing")
	}
	finalJSON, err := json.Marshal(final.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalJSON), "goose/fresh-model") || !strings.Contains(string(finalJSON), "codex/old-model") || strings.Contains(string(finalJSON), "goose/old-probe-model") {
		t.Fatalf("final recovered catalog = %s", finalJSON)
	}
	callsMu.Lock()
	gotGoose, gotCodex := gooseCalls, codexCalls
	callsMu.Unlock()
	if gotGoose != 2 || gotCodex != 0 {
		t.Fatalf("probe calls goose=%d codex=%d, want 2 and 0", gotGoose, gotCodex)
	}
}

func TestProviderCatalogRestartRecoversGooseAfterMetadataChange(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cfg := map[string]any{"providers": map[string]any{
		"goose":  map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex":  map[string]any{"enabled": true},
		"claude": map[string]any{"enabled": true},
	}}
	writer := newProviderCatalogCacheServer(home)
	writer.store.SaveDaemonConfig(cfg)
	initial := catalogFromEntries([]map[string]any{
		{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/old-model", Provider: "codex"}}},
		{"provider": "claude", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "claude/old-model", Provider: "claude"}}},
		{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/stale-model", Provider: "goose"}}},
	})
	if !writer.commitProviderCatalog("", 1, initial) {
		t.Fatal("initial catalog was not committed")
	}
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := newProviderCatalogCacheServer(home)
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var startedOnce sync.Once
	var callsMu sync.Mutex
	calls := map[string]int{}
	restarted.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		callsMu.Lock()
		calls[id]++
		callsMu.Unlock()
		if id == "goose" {
			startedOnce.Do(func() { close(started) })
			<-release
		}
		return catalogFromEntries([]map[string]any{{
			"provider": id, "enabled": true, "status": "ready",
			"models": []sdk.CatalogModel{{ID: id + "/fresh-model", Provider: id}},
		}})
	}
	readDone := make(chan *providerCatalog, 1)
	go func() { readDone <- restarted.providerCatalogOrBuild("") }()
	var first *providerCatalog
	select {
	case first = <-readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("restart read blocked on recovery probe")
	}
	if first == nil {
		t.Fatal("restart lost the unrelated cached catalog")
	}
	firstJSON, err := json.Marshal(first.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(firstJSON), "codex/old-model") || !strings.Contains(string(firstJSON), "claude/old-model") {
		t.Fatalf("restart read dropped unrelated cached providers: %s", firstJSON)
	}
	if strings.Contains(string(firstJSON), "goose/stale-model") {
		t.Fatalf("restart read returned the stale Goose model: %s", firstJSON)
	}
	awaitCatalogSignal(t, started)
	callsMu.Lock()
	beforeRelease := map[string]int{"goose": calls["goose"], "codex": calls["codex"], "claude": calls["claude"]}
	callsMu.Unlock()
	if beforeRelease["goose"] != 1 || beforeRelease["codex"] != 0 || beforeRelease["claude"] != 0 {
		t.Fatalf("restart recovery probed unrelated providers: %v", beforeRelease)
	}
	releaseOnce.Do(func() { close(release) })
	restarted.providerCatalogBuildWg.Wait()
	final := restarted.providerCatalogOrBuild("")
	if final == nil {
		t.Fatal("restarted recovered catalog is missing")
	}
	finalJSON, err := json.Marshal(final.entries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(finalJSON), "goose/fresh-model") || !strings.Contains(string(finalJSON), "codex/old-model") || !strings.Contains(string(finalJSON), "claude/old-model") {
		t.Fatalf("restart recovered catalog = %s", finalJSON)
	}
	if strings.Contains(string(finalJSON), "goose/stale-model") {
		t.Fatalf("restart recovered catalog kept the stale Goose model: %s", finalJSON)
	}
	callsMu.Lock()
	afterRelease := map[string]int{"goose": calls["goose"], "codex": calls["codex"], "claude": calls["claude"]}
	callsMu.Unlock()
	if afterRelease["goose"] != 1 || afterRelease["codex"] != 0 || afterRelease["claude"] != 0 {
		t.Fatalf("restart recovery probed unrelated providers after commit: %v", afterRelease)
	}
}

func TestInvalidateProviderCatalogsStaysStrongWhenGooseMetadataChanged(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(configDir, "config.yaml")
	if err := os.WriteFile(metadataPath, []byte("fixture-before"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newCoordinatedCatalogServer(t)
	cfg := map[string]any{"providers": map[string]any{
		"goose":  map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex":  map[string]any{"enabled": true},
		"claude": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	initial := catalogFromEntries([]map[string]any{
		{"provider": "codex", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "codex/old-model", Provider: "codex"}}},
		{"provider": "claude", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "claude/old-model", Provider: "claude"}}},
		{"provider": "goose", "enabled": true, "status": "ready", "models": []sdk.CatalogModel{{ID: "goose/stale-model", Provider: "goose"}}},
	})
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), initial) {
		t.Fatal("initial mixed catalog was not committed")
	}
	cachePath := providerCatalogCachePath(srv.homeDir)
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("initial cache missing: %v", err)
	}
	if err := os.WriteFile(metadataPath, []byte("fixture-metadata-changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var startedOnce sync.Once
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		startedOnce.Do(func() { close(started) })
		<-release
		return catalogFromEntries([]map[string]any{{"provider": only[0], "value": "obsolete"}})
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.rebuildProviderCatalogFor(context.Background(), srv.store.LoadDaemonConfig(), "", []string{"codex"})
	}()
	awaitCatalogSignal(t, started)
	srv.invalidateProviderCatalogs()
	if cached := srv.cachedProviderCatalog(""); cached != nil {
		t.Fatalf("strong invalidation downgraded to selective and kept catalog: %#v", cached.entries)
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("strong invalidation kept persisted cache: %v", err)
	}
	releaseOnce.Do(func() { close(release) })
	awaitCatalogSignal(t, done)
	srv.providerCatalogBuildWg.Wait()
	if cached := srv.cachedProviderCatalog(""); cached != nil {
		t.Fatalf("in-flight old ticket resurrected the catalog: %#v", cached.entries)
	}
	if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
		t.Fatalf("in-flight old ticket rewrote the cache: %v", err)
	}
	restarted := newProviderCatalogCacheServer(srv.homeDir)
	if cached := restarted.cachedProviderCatalog(""); cached != nil {
		t.Fatalf("cache restart revived the invalidated catalog: %#v", cached.entries)
	}
}

func TestGooseCatalogAliasInvalidatesOnlyItsOwnRoot(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	base, other := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{
		"goose": map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": base}},
		"work":  map[string]any{"extends": "goose", "env": map[string]any{"GOOSE_PATH_ROOT": other}},
	}})
	before := catalogFromEntries([]map[string]any{{"provider": "goose", "value": "base"}, {"provider": "work", "value": "old"}})
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), before) {
		t.Fatal("commit failed")
	}
	if err := os.WriteFile(filepath.Join(other, "config", "config.yaml"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, reader := range []*Server{srv, newProviderCatalogCacheServer(srv.homeDir)} {
		c := reader.cachedProviderCatalog("")
		if c == nil || catalogValues(c)["goose"] != "base" || len(c.entries) != 1 {
			t.Fatalf("expected only the base to remain: %+v", c)
		}
	}
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		return fixtureProviderCatalog(only[0], "fresh")
	}
	srv.providerCatalogOrBuild("")
	srv.providerCatalogBuildWg.Wait()
	values := catalogValues(srv.cachedProviderCatalog(""))
	if values["work"] != "fresh" || values["goose"] != "base" {
		t.Fatalf("wrong recovery targets: %v", values)
	}
}

func TestGooseCatalogCacheInvalidatesConfigurationMetadata(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	customDir := filepath.Join(configDir, "custom_providers")
	if err := os.MkdirAll(customDir, 0o700); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	srv := newProviderCatalogCacheServer(home)
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"goose": map[string]any{
		"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root},
	}}})
	commit := func() *Server {
		t.Helper()
		writer := newProviderCatalogCacheServer(home)
		if !writer.commitProviderCatalog("", 1, &providerCatalog{entries: []map[string]any{{
			"provider": "goose", "models": []sdk.CatalogModel{{ID: "backend/shared", Provider: "goose"}},
		}}}) {
			t.Fatal("cache commit rejected")
		}
		if cached := newProviderCatalogCacheServer(home).cachedProviderCatalog(""); cached == nil {
			t.Fatal("unchanged Goose configuration did not restore its catalog")
		}
		return writer
	}
	for _, path := range []string{filepath.Join(configDir, "config.yaml"), filepath.Join(configDir, "secrets.yaml"), filepath.Join(customDir, "local.json")} {
		live := commit()
		if err := os.WriteFile(path, []byte("private-fixture-value"), 0o600); err != nil {
			t.Fatal(err)
		}
		if cached := newProviderCatalogCacheServer(home).cachedProviderCatalog(""); cached != nil {
			t.Fatalf("stale catalog survived config metadata change: %s", path)
		}
		if models := live.providerModelsFromCatalog("goose", ""); len(models) != 0 {
			t.Fatalf("model control read stale Goose catalog after metadata change: %s", path)
		}
		if cached := live.cachedProviderCatalog(""); cached != nil {
			t.Fatalf("live catalog survived config metadata change: %s", path)
		}
	}
	path := filepath.Join(configDir, "config.yaml")
	for _, change := range []struct {
		name  string
		apply func()
	}{
		{"edit", func() {
			if err := os.WriteFile(path, []byte("changed-private-fixture-value"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"same-size edit with restored mtime", func() {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("changed-PRIvate-fixture-value"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}},
		{"atomic replacement", func() {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			replacement := path + ".new"
			if err := os.WriteFile(replacement, []byte("changed-private-fixture-value"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
		}},
		{"remove", func() {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		live := commit()
		change.apply()
		if live.cachedProviderCatalog("") != nil || newProviderCatalogCacheServer(home).cachedProviderCatalog("") != nil {
			t.Fatalf("%s did not invalidate Goose catalog", change.name)
		}
	}
	commit()
	if err := os.WriteFile(filepath.Join(customDir, "notes.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cached := newProviderCatalogCacheServer(home).cachedProviderCatalog(""); cached == nil {
		t.Fatal("unrelated file invalidated the Goose catalog")
	}
	cache, err := os.ReadFile(providerCatalogCachePath(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(cache), "private-fixture-value") || strings.Contains(string(cache), root) {
		t.Fatal("Goose configuration or paths leaked into persisted catalog")
	}
}
