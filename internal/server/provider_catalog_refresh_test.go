package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// A catalog build also probes the other installed provider CLIs. Allow their 30s probe budget
// plus scheduling time instead of assuming the fake Pi is the only command that runs.
const providerCatalogProbeWait = 40 * time.Second

// A workspace may answer immediately from the host catalog, but it still needs its own background
// probe: Pi can discover a different model list in that checkout.
func TestProviderCatalogHostFallbackStartsWorkspaceBuild(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeCwdCatalogFakePi(t, tmp)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	waitForHostProviderCatalogProbe(t, srv)
	host := &providerCatalog{hash: "psh_host"}
	srv.storeProviderCatalog("", host)
	project := t.TempDir()
	if got := srv.providerCatalogOrBuild(project); got != host {
		t.Fatalf("workspace cold read did not use the host fast path: %#v", got)
	}
	waitForCondition(t, providerCatalogProbeWait, func() bool {
		return srv.cachedProviderCatalog(project) != nil
	}, "workspace provider catalog probe")
	catalog := srv.cachedProviderCatalog(project)
	wantModel := "anthropic/" + filepath.Base(project)
	for _, entry := range catalog.entries {
		if entry["provider"] != "pi" {
			continue
		}
		models := entry["models"].([]sdk.CatalogModel)
		hasExpectedModel := len(models) == 1 && models[0].ID == wantModel
		if !hasExpectedModel {
			t.Fatalf("workspace probe reused another cwd's Pi models: got %#v, want %q", models, wantModel)
		}
		return
	}
	t.Fatal("workspace catalog has no Pi entry")
}

func TestPiCatalogCacheTracksWorkspaceHostWorkspace(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeCwdCatalogFakePi(t, tmp)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	project := t.TempDir()
	projectModel := "anthropic/" + filepath.Base(project)
	requirePiModel(t, srv, project, projectModel)
	hostCwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	requirePiModel(t, srv, "", "anthropic/"+filepath.Base(hostCwd))
	requirePiModel(t, srv, project, projectModel)
}

func requirePiModel(t *testing.T, srv *Server, cwd, want string) {
	t.Helper()
	models := srv.probePiModelsInCwd(t.Context(), cwd)
	hasExpectedModel := len(models) == 1 && models[0].ID == want
	if !hasExpectedModel {
		t.Fatalf("Pi models for %q = %#v, want only %q", cwd, models, want)
	}
}

// New starts the host probe immediately. Waiting for the cache pointer to change races with a fast
// fake Pi: the first read may already be the completed catalog. The cwd-specific fake model is the
// unambiguous completion signal, whether the read happened before or after the probe landed.
func waitForHostProviderCatalogProbe(t *testing.T, srv *Server) *providerCatalog {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	wantModel := "anthropic/" + filepath.Base(cwd)
	waitForCondition(t, providerCatalogProbeWait, func() bool {
		catalog := srv.cachedProviderCatalog("")
		if catalog == nil {
			return false
		}
		for _, entry := range catalog.entries {
			if entry["provider"] != "pi" {
				continue
			}
			models, _ := entry["models"].([]sdk.CatalogModel)
			return len(models) == 1 && models[0].ID == wantModel
		}
		return false
	}, "host provider catalog probe")
	return srv.providerCatalogOrBuild("")
}

func writeCwdCatalogFakePi(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	path := filepath.Join(dir, "cwd-catalog-pi.sh")
	script := `#!/bin/sh
model_id="$(basename "$PWD")"
while read line; do
  req_id=$(echo "$line" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
  [ -z "$req_id" ] && req_id="req_1"
  case "$line" in
    *'"type":"get_state"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"get_state\",\"success\":true,\"data\":{\"sessionId\":\"sess_fake_1\",\"sessionFile\":\"$0.jsonl\",\"thinkingLevel\":\"medium\",\"isStreaming\":false,\"isCompacting\":false,\"messageCount\":0,\"pendingMessageCount\":0}}"
      ;;
    *'"type":"get_available_models"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"get_available_models\",\"success\":true,\"data\":{\"models\":[{\"provider\":\"anthropic\",\"id\":\"$model_id\",\"name\":\"$model_id\"}]}}"
      ;;
    *'"type":"get_commands"'*)
      echo "{\"type\":\"response\",\"id\":\"$req_id\",\"command\":\"get_commands\",\"success\":true,\"data\":{\"commands\":[]}}"
      ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProviderCatalogRetriesBuildInvalidatedWhileProbing(t *testing.T) {
	tmp := t.TempDir()
	project := t.TempDir()
	piCommand, started, release := writeBlockingCwdCatalogFakePi(t, tmp, project)
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: piCommand}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	host := waitForHostProviderCatalogProbe(t, srv)
	if got := srv.providerCatalogOrBuild(project); got != host {
		t.Fatal("workspace cold read did not use the host catalog")
	}
	waitForCondition(t, providerCatalogProbeWait, func() bool {
		return hasFile(started)
	}, "workspace probe to start")

	// A home refresh invalidates W1 and publishes a fresh host catalog. The client's workspace
	// refetch arrives while W1 still owns the build marker.
	srv.invalidateProviderCatalogs()
	refreshedHost := &providerCatalog{hash: "psh_refreshed_host"}
	srv.storeProviderCatalog("", refreshedHost)
	if got := srv.providerCatalogOrBuild(project); got != refreshedHost {
		t.Fatal("workspace refetch did not use the refreshed host catalog")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	waitForCondition(t, providerCatalogProbeWait, func() bool {
		return srv.cachedProviderCatalog(project) != nil
	}, "replacement workspace provider catalog")
}

func TestProviderCatalogRetriesWithFreshProbeDeadline(t *testing.T) {
	tmp := t.TempDir()
	project := t.TempDir()
	piCommand, started, _ := writeBlockingCwdCatalogFakePi(t, tmp, project)
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: piCommand}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	host := waitForHostProviderCatalogProbe(t, srv)
	srv.providerCatalogProbeTimeout = 50 * time.Millisecond
	if got := srv.providerCatalogOrBuild(project); got != host {
		t.Fatal("workspace cold read did not use the host catalog")
	}
	waitForCondition(t, providerCatalogProbeWait, func() bool {
		return hasFile(started)
	}, "workspace probe to start")

	srv.invalidateProviderCatalogs()
	refreshedHost := &providerCatalog{hash: "psh_refreshed_host"}
	srv.storeProviderCatalog("", refreshedHost)
	if got := srv.providerCatalogOrBuild(project); got != refreshedHost {
		t.Fatal("workspace refetch did not use the refreshed host catalog")
	}
	waitForCondition(t, providerCatalogProbeWait, func() bool {
		return hasFile(started + ".retry")
	}, "replacement probe after the first attempt timed out")
	waitForCondition(t, providerCatalogProbeWait, func() bool {
		return srv.cachedProviderCatalog(project) != nil
	}, "workspace catalog after the first attempt timed out")
}

func hasFile(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func writeBlockingCwdCatalogFakePi(t *testing.T, dir, project string) (string, string, string) {
	t.Helper()
	inner := writeCwdCatalogFakePi(t, dir)
	started := filepath.Join(dir, "workspace-probe-started")
	release := filepath.Join(dir, "workspace-probe-release")
	path := filepath.Join(dir, "blocking-cwd-catalog-pi.sh")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$(basename "$PWD")" = %q ]; then
  if [ -f %q ]; then
    : > %q
  else
    : > %q
    while [ ! -f %q ]; do sleep 0.01; done
  fi
fi
exec %q "$@"
`, filepath.Base(project), started, started+".retry", started, release, inner)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, started, release
}

func TestProviderCatalogRefreshPathsAreSingleFlight(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	waiterStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var builds atomic.Int32
	var active atomic.Int32
	var overlap atomic.Bool
	srv.providerCatalogWaitStarted = func() { close(waiterStarted) }
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		if active.Add(1) != 1 {
			overlap.Store(true)
		}
		defer active.Add(-1)
		build := builds.Add(1)
		if build == 1 {
			close(firstStarted)
			<-releaseFirst
		} else if build == 2 {
			close(secondStarted)
		}
		return &providerCatalog{generatedAt: time.Now().UTC().Format(time.RFC3339Nano), entries: []map[string]any{{
			"provider": "pi", "enabled": true, "status": "ready",
			"models": []sdk.CatalogModel{{ID: "pi/default", Provider: "pi", IsDefault: true, IsSelectable: true}},
		}}}
	}

	project := t.TempDir()
	if !srv.startProviderCatalogBuild(project) {
		t.Fatal("startup catalog build did not start")
	}
	<-firstStarted
	manualDone := make(chan struct{})
	go func() {
		defer close(manualDone)
		srv.rebuildProviderCatalogFor(context.Background(), srv.store.LoadDaemonConfig(), project, []string{"pi"})
	}()
	<-waiterStarted
	select {
	case <-secondStarted:
		t.Fatal("manual refresh overlapped the startup catalog build")
	default:
	}
	close(releaseFirst)
	select {
	case <-secondStarted:
	case <-time.After(providerCatalogProbeWait):
		t.Fatal("manual refresh did not start after the startup build finished")
	}
	select {
	case <-manualDone:
	case <-time.After(providerCatalogProbeWait):
		t.Fatal("manual refresh did not finish")
	}
	if overlap.Load() || builds.Load() != 2 {
		t.Fatalf("catalog probes overlapped or had unexpected count: overlap=%t builds=%d", overlap.Load(), builds.Load())
	}
}

// The settings sheet refreshes the host scope while the composer reads a workspace scope. A host
// refresh must invalidate every workspace copy or a reload keeps answering from the old catalog.
func TestProviderSettingsRefreshInvalidatesWorkspaceCatalogs(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFakePiScript(t, tmp)}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	project := t.TempDir()
	srv.storeProviderCatalog("", &providerCatalog{hash: "psh_old_host"})
	srv.storeProviderCatalog(project, &providerCatalog{hash: "psh_old_project"})
	raw, _ := json.Marshal(map[string]any{
		"type":      "refresh_providers_snapshot_request",
		"requestId": "refresh-settings",
		"providers": []string{"pi"},
	})
	srv.handleSessionMessage(context.Background(), &recordingSink{}, raw)

	if cached := srv.cachedProviderCatalog(project); cached != nil {
		t.Fatalf("settings refresh kept the stale workspace catalog: %#v", cached)
	}
	cached := srv.cachedProviderCatalog("")
	hasRefreshedHost := cached != nil && cached.hash != "psh_old_host"
	if !hasRefreshedHost {
		t.Fatalf("settings refresh did not rebuild the host catalog: %#v", cached)
	}
}

func TestTargetedProviderCatalogBuildSkipsPiUnlessRequested(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell helper")
	}
	tmp := t.TempDir()
	marker := filepath.Join(tmp, "pi-probed")
	inner := writeFakePiScript(t, tmp)
	pi := filepath.Join(tmp, "pi.sh")
	script := fmt.Sprintf("#!/bin/sh\n: > %q\nexec %q \"$@\"\n", marker, inner)
	if err := os.WriteFile(pi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: pi, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.buildProviderCatalogFor(context.Background(), srv.store.LoadDaemonConfig(), "", []string{"codex"})
	if hasFile(marker) {
		t.Fatal("targeted Codex catalog build also probed Pi")
	}
}

func TestProviderCatalogManualRefreshResetsOnlyRequestedProvider(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{
		{"provider": "pi", "enabled": true},
		{"provider": "codex", "enabled": true},
	}})
	old := time.Now().Add(-2 * providerCatalogRefreshInterval)
	srv.providerCatalogMu.Lock()
	srv.providerCatalogRefreshLast = map[string]time.Time{"pi": old, "codex": old}
	srv.providerCatalogMu.Unlock()

	srv.recordProviderCatalogRefresh([]string{"pi"})

	srv.providerCatalogMu.Lock()
	piLast := srv.providerCatalogRefreshLast["pi"]
	codexLast := srv.providerCatalogRefreshLast["codex"]
	srv.providerCatalogMu.Unlock()
	if !piLast.After(old) {
		t.Fatalf("Pi refresh schedule was not reset: %s", piLast)
	}
	if !codexLast.Equal(old) {
		t.Fatalf("manual Pi refresh moved Codex schedule: got %s want %s", codexLast, old)
	}
}
func TestProviderCatalogRefreshScheduleResetsTickOnWake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 1)
	ticks := make(chan chan time.Time, 4)
	refreshed := make(chan struct{}, 2)
	after := func(time.Duration) <-chan time.Time {
		tick := make(chan time.Time, 1)
		ticks <- tick
		return tick
	}
	go runProviderCatalogRefreshSchedule(ctx, wake, func(context.Context) { refreshed <- struct{}{} }, after)
	first := <-ticks
	wake <- struct{}{}
	second := <-ticks
	select {
	case <-first:
		t.Fatal("manual refresh did not reset the scheduled deadline")
	default:
	}
	second <- time.Unix(1, 0)
	<-refreshed
	third := <-ticks
	third <- time.Unix(2, 0)
	<-refreshed
	cancel()
}
