package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestProviderCatalogSharedGooseResultRespectsMetadataChange(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"providers": map[string]any{"goose": map[string]any{
		"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root},
	}}}
	srv.store.SaveDaemonConfig(cfg)
	var calls int
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls++
		return fixtureProviderCatalog("goose", fmt.Sprintf("generation-%d", calls))
	}
	srv.rebuildProviderCatalogFor(context.Background(), cfg, "", []string{"goose"})
	if err := os.WriteFile(filepath.Join(root, "config", "config.yaml"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	srv.rebuildProviderCatalog(context.Background(), cfg, workspace, []string{"goose"}, catalogRefreshWarmup)
	catalog := srv.cachedProviderCatalog(workspace)
	if catalog == nil || calls != 2 {
		t.Fatalf("changed Goose metadata reused stale global discovery: calls=%d catalog=%#v", calls, catalog)
	}
	if got := catalogValues(catalog)["goose"]; got != "generation-2" {
		t.Fatalf("wrong Goose generation: %q", got)
	}
}

func TestProviderCatalogCanceledGlobalJoinKeepsOwner(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	first, second := t.TempDir(), t.TempDir()
	for _, cwd := range []string{first, second} {
		srv.storeProviderCatalog(cwd, fixtureProviderCatalog("codex", "old"))
	}
	started, joined, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	srv.providerCatalogWaitStarted = func() { close(joined) }
	var calls atomic.Int32
	srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls.Add(1)
		close(started)
		<-release
		if ctx.Err() != nil {
			t.Error("canceling global join canceled the owner")
		}
		return fixtureProviderCatalog("codex", "new")
	}
	ownerDone, waiterDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ownerDone)
		srv.rebuildProviderCatalogFor(context.Background(), nil, first, []string{"codex"})
	}()
	awaitCatalogSignal(t, started)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { defer close(waiterDone); srv.rebuildProviderCatalogFor(ctx, nil, second, []string{"codex"}) }()
	awaitCatalogSignal(t, joined)
	cancel()
	awaitCatalogSignal(t, waiterDone)
	release <- struct{}{}
	awaitCatalogSignal(t, ownerDone)
	if calls.Load() != 1 || catalogValues(srv.cachedProviderCatalog(first))["codex"] != "new" || catalogValues(srv.cachedProviderCatalog(second))["codex"] != "old" {
		t.Fatal("canceled global join duplicated a probe or published late data")
	}
}

func TestProviderCatalogDirectoryChecksRemainBoundedAfterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newProviderCatalogCacheServer(t.TempDir())
		for range 12 {
			srv.storeProviderCatalog(t.TempDir(), fixtureProviderCatalog("codex", "old"))
		}
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		var active atomic.Int32
		srv.providerCatalogDirectories.stat = func(string) error {
			active.Add(1)
			defer active.Add(-1)
			<-release
			return nil
		}
		srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
			return fixtureProviderCatalog("codex", "new")
		}
		for range 2 {
			srv.pushProviderSnapshot(context.Background(), nil, []string{"codex"}, "")
			if got := active.Load(); got != 4 {
				t.Fatalf("timed-out directory checks consumed %d active slots, want 4", got)
			}
		}
		once.Do(func() { close(release) })
		synctest.Wait()
		if active.Load() != 0 {
			t.Fatal("directory checks did not release capacity")
		}
	})
}

func TestProviderCatalogDisabledPiDoesNotStartDiscovery(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	srv := newProviderCatalogCacheServer(t.TempDir())
	srv.piCommand = os.Getenv("PI_COMMAND")
	cfg := map[string]any{"providers": map[string]any{"pi": map[string]any{"enabled": false}}}
	srv.buildProviderCatalogFor(context.Background(), cfg, "", []string{"pi"})
	assertNoProbes()
}

func TestProviderCatalogSharedFailureKeepsEachScopesMetadata(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	first, second := t.TempDir(), t.TempDir()
	for _, cwd := range []string{first, second} {
		srv.storeProviderCatalog(cwd, catalogFromEntries([]map[string]any{{"provider": "codex", "models": []string{cwd}, "fetchedAt": cwd}}))
	}
	started, joined, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer close(release)
	srv.providerCatalogWaitStarted = func() { close(joined) }
	var calls atomic.Int32
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls.Add(1)
		close(started)
		<-release
		return catalogFromEntries([]map[string]any{{"provider": "codex", "status": "error", "error": "temporary failure"}})
	}
	done := make(chan struct{}, 2)
	go func() {
		srv.rebuildProviderCatalogFor(context.Background(), nil, first, []string{"codex"})
		done <- struct{}{}
	}()
	awaitCatalogSignal(t, started)
	go func() {
		srv.rebuildProviderCatalogFor(context.Background(), nil, second, []string{"codex"})
		done <- struct{}{}
	}()
	awaitCatalogSignal(t, joined)
	release <- struct{}{}
	<-done
	<-done
	if calls.Load() != 1 {
		t.Fatalf("identical global discovery ran %d times", calls.Load())
	}
	for _, cwd := range []string{first, second} {
		entry := srv.cachedProviderCatalog(cwd).entries[0]
		if !reflect.DeepEqual(entry["models"], []string{cwd}) || entry["fetchedAt"] != cwd {
			t.Fatalf("shared failure mixed scope metadata: %q %#v", cwd, entry)
		}
	}
}

func TestProviderCatalogUncertainDirectoryChecksRetainTargets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newProviderCatalogCacheServer(t.TempDir())
		denied, slow := t.TempDir(), t.TempDir()
		for _, cwd := range []string{denied, slow} {
			srv.storeProviderCatalog(cwd, fixtureProviderCatalog("pi", "old"))
		}
		releaseStat := make(chan struct{})
		var releaseOnce sync.Once
		defer releaseOnce.Do(func() { close(releaseStat) })
		srv.providerCatalogDirectories.stat = func(cwd string) error {
			if cwd == denied {
				return &os.PathError{Op: "stat", Path: cwd, Err: os.ErrPermission}
			}
			<-releaseStat
			return nil
		}
		var calls int
		srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
			calls++
			return fixtureProviderCatalog(only[0], "fresh")
		}
		srv.pushProviderSnapshot(context.Background(), nil, []string{"pi"}, "")
		if calls != 3 {
			t.Fatalf("uncertain directory checks discarded refresh targets: %d probes", calls)
		}
		for _, cwd := range []string{denied, slow} {
			if got := catalogValues(srv.cachedProviderCatalog(cwd))["pi"]; got != "fresh" {
				t.Fatalf("uncertain scope removed: %q %q", cwd, got)
			}
		}
		releaseOnce.Do(func() { close(releaseStat) })
		synctest.Wait()
	})
}

func TestProviderCatalogPruningRetainsMissingScopeWithActiveReader(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	missing := filepath.Join(t.TempDir(), "removed")
	srv.storeProviderCatalog(missing, fixtureProviderCatalog("pi", "old"))
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, cwd string, only []string) *providerCatalog {
		if cwd == missing {
			calls.Add(1)
			close(started)
			<-release
		}
		return fixtureProviderCatalog(only[0], "fresh")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.rebuildProviderCatalogFor(context.Background(), nil, missing, []string{"pi"})
	}()
	awaitCatalogSignal(t, started)
	srv.pushProviderSnapshot(context.Background(), nil, []string{"codex"}, "")
	if got := catalogValues(srv.cachedProviderCatalog(missing))["pi"]; got != "old" || calls.Load() != 1 {
		t.Fatalf("pruning disrupted active scope: %q, calls=%d", got, calls.Load())
	}
	release <- struct{}{}
	awaitCatalogSignal(t, done)
}

func TestProviderCatalogUnavailableGlobalResultIsShared(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	scopes := []string{"", t.TempDir(), t.TempDir()}
	for _, cwd := range scopes {
		srv.storeProviderCatalog(cwd, fixtureProviderCatalog("codex", "old"))
	}
	calls := 0
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls++
		return catalogFromEntries([]map[string]any{{"provider": "codex", "status": "unavailable", "enabled": true}})
	}
	srv.pushProviderSnapshot(context.Background(), nil, []string{"codex"}, "")
	if calls != 1 {
		t.Fatalf("unavailable global provider was probed %d times", calls)
	}
	for _, cwd := range scopes {
		if got := srv.cachedProviderCatalog(cwd).entries[0]["status"]; got != "unavailable" {
			t.Fatalf("unavailable result lost in %q: %v", cwd, got)
		}
	}
}

func TestProviderCatalogQueuedProbeGetsFreshDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newProviderCatalogCacheServer(t.TempDir())
		first, second := t.TempDir(), t.TempDir()
		started := make(chan context.Context, 2)
		release := make(chan struct{})
		var once sync.Once
		defer once.Do(func() { close(release) })
		srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, cwd string, only []string) *providerCatalog {
			started <- ctx
			if cwd == first {
				<-release
			}
			return fixtureProviderCatalog(only[0], "fresh")
		}
		done := make(chan struct{}, 2)
		go func() {
			srv.rebuildProviderCatalogFor(context.Background(), nil, first, []string{"pi"})
			done <- struct{}{}
		}()
		<-started
		go func() {
			srv.rebuildProviderCatalogFor(context.Background(), nil, second, []string{"pi"})
			done <- struct{}{}
		}()
		synctest.Wait()
		select {
		case <-started:
			t.Fatal("same provider occupied multiple active slots")
		default:
		}
		time.Sleep(10 * time.Second)
		once.Do(func() { close(release) })
		secondCtx := <-started
		deadline, ok := secondCtx.Deadline()
		if !ok || !deadline.Equal(time.Now().Add(30*time.Second)) {
			t.Fatalf("queue consumed probe budget: %v, present=%v", deadline, ok)
		}
		<-done
		<-done
	})
}

func TestProviderCatalogQueuedWorkStopsOnRetirement(t *testing.T) {
	for _, id := range []string{"pi", "codex"} {
		for _, shutdown := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/shutdown=%v", id, shutdown), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					srv := newProviderCatalogCacheServer(t.TempDir())
					bg, cancel := context.WithCancel(context.Background())
					srv.bgCtx = bg
					defer cancel()
					first, second := t.TempDir(), t.TempDir()
					for _, cwd := range []string{first, second} {
						srv.storeProviderCatalog(cwd, fixtureProviderCatalog(id, "old"))
					}
					started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
					var releaseOnce sync.Once
					defer releaseOnce.Do(func() { close(release) })
					var calls atomic.Int32
					srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
						if calls.Add(1) == 1 {
							close(started)
							<-ctx.Done()
							close(canceled)
							<-release // Cancellation cannot release active capacity before the adapter exits.
							return fixtureProviderCatalog(id, "late")
						}
						return fixtureProviderCatalog(id, "replacement")
					}
					ownerDone, queuedDone := make(chan struct{}), make(chan struct{})
					go func() {
						defer close(ownerDone)
						srv.rebuildProviderCatalogFor(context.Background(), nil, first, []string{id})
					}()
					<-started
					go func() {
						defer close(queuedDone)
						srv.rebuildProviderCatalogFor(context.Background(), nil, second, []string{id})
					}()
					synctest.Wait()
					if shutdown {
						srv.closeProviderCatalogCache()
						cancel()
					} else {
						srv.invalidateProviderCatalogs()
					}
					<-canceled
					synctest.Wait()
					select {
					case <-queuedDone:
					default:
						t.Fatal("retired queued or joined work did not stop")
					}
					if calls.Load() != 1 {
						t.Fatal("retired queued work started a probe")
					}
					if shutdown {
						if _, current := srv.rebuildProviderCatalogFor(context.Background(), nil, second, []string{id}); current {
							t.Fatal("shutdown accepted new work")
						}
						releaseOnce.Do(func() { close(release) })
						<-ownerDone
						if got := catalogValues(srv.cachedProviderCatalog(first)); !reflect.DeepEqual(got, map[string]string{id: "old"}) {
							t.Fatalf("shutdown accepted late data: %v", got)
						}
						return
					}
					replacementDone := make(chan struct{})
					go func() {
						defer close(replacementDone)
						srv.rebuildProviderCatalogFor(context.Background(), nil, second, []string{id})
					}()
					synctest.Wait()
					if calls.Load() != 1 {
						t.Fatal("invalidation released capacity still occupied by a canceled probe")
					}
					releaseOnce.Do(func() { close(release) })
					<-ownerDone
					<-replacementDone
					if got := catalogValues(srv.cachedProviderCatalog(second))[id]; got != "replacement" || calls.Load() != 2 {
						t.Fatalf("replacement lost after retirement: value=%q calls=%d", got, calls.Load())
					}
				})
			})
		}
	}
}

func TestProviderCatalogRefreshPrunesConfirmedMissingWorkspaces(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	live := t.TempDir()
	missing := filepath.Join(t.TempDir(), "removed-worktree")
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{live, missing, file} {
		srv.storeProviderCatalog(cwd, fixtureProviderCatalog("pi", "old"))
	}
	calls := make(map[string]int)
	var mu sync.Mutex
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, cwd string, only []string) *providerCatalog {
		mu.Lock()
		calls[cwd]++
		mu.Unlock()
		return fixtureProviderCatalog(only[0], "fresh")
	}
	srv.pushProviderSnapshot(context.Background(), nil, []string{"pi"}, "")
	if calls[missing] != 0 || calls[file] != 0 || calls[live] != 1 || calls[""] != 1 {
		t.Fatalf("refresh probed a confirmed missing workspace: %v", calls)
	}
	if srv.cachedProviderCatalog(missing) != nil || srv.cachedProviderCatalog(file) != nil {
		t.Fatal("confirmed missing workspace remained cached")
	}
	if got := catalogValues(srv.cachedProviderCatalog(live))["pi"]; got != "fresh" {
		t.Fatalf("live workspace was not refreshed: %q", got)
	}
}

func TestProviderCatalogSettingsReusesGlobalDiscoveryAcrossWorkspaces(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	scopes := []string{""}
	for range 8 {
		scopes = append(scopes, t.TempDir())
	}
	for _, cwd := range scopes {
		srv.storeProviderCatalog(cwd, &providerCatalog{entries: []map[string]any{
			{"provider": "pi", "value": "old-pi"}, {"provider": "codex", "value": "old-codex"},
		}})
	}
	var mu sync.Mutex
	calls := make(map[string]int)
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, cwd string, only []string) *providerCatalog {
		mu.Lock()
		calls[only[0]]++
		mu.Unlock()
		return fixtureProviderCatalog(only[0], "fresh-"+cwd)
	}
	srv.pushProviderSnapshot(context.Background(), nil, []string{"pi", "codex"}, "")
	if calls["codex"] != 1 || calls["pi"] != len(scopes) {
		t.Fatalf("global/scoped discovery calls = %v, want codex=1 pi=%d", calls, len(scopes))
	}
	for _, cwd := range scopes {
		values := catalogValues(srv.cachedProviderCatalog(cwd))
		if values["codex"] != "fresh-" || values["pi"] != "fresh-"+cwd {
			t.Fatalf("scope %q lost its global or local catalog: %v", cwd, values)
		}
	}
	// A subsequent explicit refresh still probes, rather than reusing a stale global result.
	srv.pushProviderSnapshot(context.Background(), nil, []string{"codex"}, "")
	if calls["codex"] != 2 {
		t.Fatalf("manual refresh reused a stale global result: %v", calls)
	}
}

func TestProviderCatalogManyWorkspacesBoundActiveProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newProviderCatalogCacheServer(t.TempDir())
		ids := make([]string, 6)
		configured := make(map[string]any)
		for i := range ids {
			ids[i] = fmt.Sprintf("scoped-%d", i)
			configured[ids[i]] = map[string]any{"extends": "pi"}
		}
		cfg := map[string]any{"providers": configured}
		for range 5 {
			srv.storeProviderCatalog(t.TempDir(), fixtureProviderCatalog(ids[0], "old"))
		}
		var active atomic.Int32
		var maximum atomic.Int32
		release := make(chan struct{})
		srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
			n := active.Add(1)
			for old := maximum.Load(); n > old; old = maximum.Load() {
				if maximum.CompareAndSwap(old, n) {
					break
				}
			}
			defer active.Add(-1)
			<-release
			return fixtureProviderCatalog(only[0], "fresh")
		}
		done := make(chan struct{})
		go func() { defer close(done); srv.pushProviderSnapshot(context.Background(), cfg, ids, "") }()
		defer func() { close(release); <-done }()
		synctest.Wait()
		if got := active.Load(); got != 4 {
			t.Fatalf("active external probes = %d, want bounded parallelism of 4", got)
		}
	})
}

func TestProviderCatalogGooseMetadataChangePreservesUnrelatedProviderDiscovery(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"providers": map[string]any{
		"goose": map[string]any{"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root}},
		"codex": map[string]any{"enabled": true},
	}}
	srv.store.SaveDaemonConfig(cfg)
	var mu sync.Mutex
	calls := make(map[string]int)
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		mu.Lock()
		calls[only[0]]++
		generation := calls[only[0]]
		mu.Unlock()
		return fixtureProviderCatalog(only[0], fmt.Sprintf("%s-generation-%d", only[0], generation))
	}
	srv.rebuildProviderCatalogFor(context.Background(), cfg, "", []string{"codex"})
	if calls["codex"] != 1 {
		t.Fatalf("initial Codex probe calls = %d, want 1", calls["codex"])
	}
	if err := os.WriteFile(filepath.Join(root, "config", "config.yaml"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := srv.cachedProviderCatalog("")
	if host == nil {
		t.Fatal("Goose metadata change discarded the unrelated host catalog")
	}
	if got := catalogValues(host)["codex"]; got != "codex-generation-1" {
		t.Fatalf("host Codex discovery changed after Goose metadata update: %q", got)
	}
	if _, hasGoose := catalogValues(host)["goose"]; hasGoose {
		t.Fatal("stale Goose entry survived metadata change")
	}
	workspace := t.TempDir()
	srv.rebuildProviderCatalog(context.Background(), cfg, workspace, []string{"codex"}, catalogRefreshWarmup)
	mu.Lock()
	codexCalls := calls["codex"]
	mu.Unlock()
	if codexCalls != 1 {
		t.Fatalf("Goose metadata change invalidated unrelated Codex discovery: calls=%d", codexCalls)
	}
	if got := catalogValues(srv.cachedProviderCatalog(workspace))["codex"]; got != "codex-generation-1" {
		t.Fatalf("workspace Codex discovery = %q, want reused global generation", got)
	}
}

func TestProviderCatalogScopedGooseRefreshReprobesOnMetadataChangeDuringProbe(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"providers": map[string]any{"goose": map[string]any{
		"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root},
	}}}
	srv.store.SaveDaemonConfig(cfg)
	started, joined := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var joinOnce sync.Once
	srv.providerCatalogWaitStarted = func() { joinOnce.Do(func() { close(joined) }) }
	var calls atomic.Int64
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		n := calls.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		return fixtureProviderCatalog(only[0], fmt.Sprintf("generation-%d", n))
	}
	workspace := t.TempDir()
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		srv.rebuildProviderCatalogFor(context.Background(), cfg, workspace, []string{"goose"})
	}()
	awaitCatalogSignal(t, started)
	if err := os.WriteFile(filepath.Join(root, "config", "config.yaml"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		srv.rebuildProviderCatalogFor(context.Background(), cfg, workspace, []string{"goose"})
	}()
	awaitCatalogSignal(t, joined)
	releaseOnce.Do(func() { close(release) })
	awaitCatalogSignal(t, firstDone)
	awaitCatalogSignal(t, secondDone)
	if got := calls.Load(); got != 2 {
		t.Fatalf("Goose metadata change during probe did not start a fresh discovery: calls=%d", got)
	}
	catalog := srv.cachedProviderCatalog(workspace)
	if catalog == nil {
		t.Fatal("fresh Goose discovery was not cached")
	}
	if got := catalogValues(catalog)["goose"]; got != "generation-2" {
		t.Fatalf("cached Goose generation = %q, want generation-2", got)
	}
}

func TestProviderCatalogScopedGooseDiscoveryIsNotSharedAcrossWorkspaces(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"providers": map[string]any{"goose": map[string]any{
		"extends": "acp", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root},
	}}}
	srv.store.SaveDaemonConfig(cfg)
	var mu sync.Mutex
	calls := make(map[string]int)
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, cwd string, only []string) *providerCatalog {
		mu.Lock()
		calls[cwd]++
		generation := calls[cwd]
		mu.Unlock()
		return fixtureProviderCatalog(only[0], fmt.Sprintf("%s-generation-%d", cwd, generation))
	}
	scopes := []string{"", t.TempDir(), t.TempDir()}
	for _, cwd := range scopes {
		srv.rebuildProviderCatalog(context.Background(), cfg, cwd, []string{"goose"}, catalogRefreshWarmup)
		mu.Lock()
		gotCalls := calls[cwd]
		mu.Unlock()
		if gotCalls != 1 {
			t.Fatalf("scope %q Goose probes = %d, want one per scope", cwd, gotCalls)
		}
		if got := catalogValues(srv.cachedProviderCatalog(cwd))["goose"]; got != fmt.Sprintf("%s-generation-1", cwd) {
			t.Fatalf("scope %q Goose discovery = %q, want its own result", cwd, got)
		}
	}
}

func TestProviderCatalogSharedGooseOverrideRespectsMetadataChange(t *testing.T) {
	srv := newProviderCatalogCacheServer(t.TempDir())
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"providers": map[string]any{"goose": map[string]any{
		"extends": "claude", "command": []any{"uninstalled-goose", "acp"}, "env": map[string]any{"GOOSE_PATH_ROOT": root},
	}}}
	srv.store.SaveDaemonConfig(cfg)
	var calls int
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls++
		return fixtureProviderCatalog("goose", fmt.Sprintf("generation-%d", calls))
	}
	srv.rebuildProviderCatalogFor(context.Background(), cfg, "", []string{"goose"})
	if err := os.WriteFile(filepath.Join(root, "config", "config.yaml"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	srv.rebuildProviderCatalog(context.Background(), cfg, workspace, []string{"goose"}, catalogRefreshWarmup)
	catalog := srv.cachedProviderCatalog(workspace)
	if catalog == nil || calls != 2 {
		t.Fatalf("changed Goose metadata reused stale shared discovery: calls=%d catalog=%#v", calls, catalog)
	}
	if got := catalogValues(catalog)["goose"]; got != "generation-2" {
		t.Fatalf("wrong Goose generation: %q", got)
	}
}
