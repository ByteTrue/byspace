package server

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

type catalogScheduleClock struct {
	now  time.Time
	next *catalogScheduleTick
}
type catalogScheduleTick struct {
	at       time.Time
	run      func()
	canceled bool
}

func (c *catalogScheduleClock) Now() time.Time { return c.now }
func (c *catalogScheduleClock) AfterFunc(delay time.Duration, run func()) func() {
	tick := &catalogScheduleTick{at: c.now.Add(delay), run: run}
	c.next = tick
	return func() { tick.canceled = true }
}
func (c *catalogScheduleClock) advance(d time.Duration) {
	end := c.now.Add(d)
	for c.next != nil && !c.next.at.After(end) {
		tick := c.next
		c.next = nil
		c.now = tick.at
		if !tick.canceled {
			tick.run()
		}
	}
	c.now = end
}
func TestProviderScheduleStaggersDueProviders(t *testing.T) {
	clock := &catalogScheduleClock{now: time.Unix(0, 0)}
	started := make(chan string, 10)
	release := make(chan struct{})
	defer close(release)
	schedule := newProviderRefreshSchedule(context.Background(), 30*time.Minute, clock, func(_ context.Context, id string) { started <- id; <-release })
	defer schedule.stop()
	schedule.setProviders([]string{"pi", "codex", "claude"})
	if got := clock.next.at.Sub(clock.now); got != 10*time.Minute {
		t.Fatalf("tick=%v, want 10m", got)
	}
	clock.advance(29 * time.Minute)
	select {
	case id := <-started:
		t.Fatalf("early refresh: %s", id)
	default:
	}
	clock.advance(time.Minute)
	if id := <-started; id != "pi" {
		t.Fatalf("first=%s", id)
	}
	clock.advance(10 * time.Minute)
	if id := <-started; id != "codex" {
		t.Fatalf("second=%s", id)
	}
	clock.advance(10 * time.Minute)
	if id := <-started; id != "claude" {
		t.Fatalf("third=%s", id)
	}
	// All three are blocked; even when overdue, no duplicate probe can start.
	clock.advance(time.Hour)
	select {
	case id := <-started:
		t.Fatalf("duplicate refresh: %s", id)
	default:
	}
}

func TestProviderScheduleManualResetAndMembership(t *testing.T) {
	clock := &catalogScheduleClock{now: time.Unix(0, 0)}
	started := make(chan string, 10)
	release := make(chan struct{})
	defer close(release)
	schedule := newProviderRefreshSchedule(context.Background(), 30*time.Minute, clock, func(_ context.Context, id string) { started <- id; <-release })
	defer schedule.stop()
	schedule.setProviders([]string{"pi", "codex"})
	retiredTick := clock.next
	clock.advance(20 * time.Minute)
	schedule.recordRefresh([]string{"pi"})
	clock.advance(10 * time.Minute)
	if id := <-started; id != "codex" {
		t.Fatalf("manual Pi reset moved Codex deadline: %s", id)
	}
	schedule.setProviders([]string{"pi", "claude"})
	if !retiredTick.canceled {
		t.Fatal("membership left an old timer active")
	}
	clock.advance(30 * time.Minute)
	if id := <-started; id != "pi" {
		t.Fatalf("new provider was due too early: %s", id)
	}
	clock.advance(15 * time.Minute)
	if id := <-started; id != "claude" {
		t.Fatalf("new provider did not get its own interval: %s", id)
	}
	schedule.setProviders(nil)
	if clock.next != nil && !clock.next.canceled {
		t.Fatal("empty membership kept timer")
	}
}

func TestProviderScheduleCancellationAndShutdown(t *testing.T) {
	for _, cancelContext := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelContext), func(t *testing.T) {
			clock := &catalogScheduleClock{now: time.Unix(0, 0)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan string, 1)
			schedule := newProviderRefreshSchedule(ctx, 30*time.Minute, clock, func(_ context.Context, id string) { started <- id })
			schedule.setProviders([]string{"pi"})
			oldTick := clock.next
			if cancelContext {
				cancel()
			} else {
				schedule.stop()
			}
			clock.advance(time.Hour)
			oldTick.run() // Even a timer already dispatched when Stop ran must be harmless.
			select {
			case id := <-started:
				t.Fatalf("refresh after shutdown: %s", id)
			default:
			}
			schedule.stop()
			schedule.setProviders([]string{"codex"})
			if clock.next != nil && !clock.next.canceled {
				t.Fatal("shutdown left a timer active")
			}
		})
	}
}

// The fixture's builder returns real catalog-shaped data without discovering any installed CLI.
func newCoordinatedCatalogServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}
func fixtureProviderCatalog(id, value string) *providerCatalog {
	return &providerCatalog{generatedAt: "2026-01-01T00:00:00Z", entries: []map[string]any{{"provider": id, "enabled": true, "status": "ready", "value": value}}}
}
func catalogValues(c *providerCatalog) map[string]string {
	values := map[string]string{}
	for _, entry := range c.entries {
		id, _ := entry["provider"].(string)
		value, _ := entry["value"].(string)
		values[id] = value
	}
	return values
}

// Keep synchronization helpers in this fixture: no sleeps or process probing establish ordering.
func awaitCatalogSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("catalog operation did not reach fixture barrier")
	}
}

func TestProviderCoordinationTargetedRefreshDoesNotProbeUnrelatedInstalledProviders(t *testing.T) {
	assertNoProbes := providerfixture.InstallSentinels(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	cwd, config := catalogSelectedLauncherConfig(t, "codex")
	srv := newCoordinatedCatalogServer(t)
	entries := providersFromConfig(srv.store.LoadDaemonConfig())
	for _, id := range []string{"claude", "codex", "opencode"} {
		entries[id] = map[string]any{"enabled": true, "command": []any{os.Getenv(strings.ToUpper(id) + "_COMMAND")}}
	}
	entries["fixture-codex"] = config
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	srv.startProviderCatalogRefreshScheduler()
	srv.recordProviderCatalogRefresh([]string{"fixture-codex"})
	if got := srv.providerCatalogSchedule.providers; !reflect.DeepEqual(got, []string{"claude", "codex", "opencode", "fixture-codex"}) {
		t.Fatalf("scheduler participants = %v", got)
	}
	catalog, current := srv.rebuildProviderCatalogFor(t.Context(), srv.store.LoadDaemonConfig(), cwd, []string{"fixture-codex"})
	if !current {
		t.Fatal("targeted refresh did not commit")
	}
	var models []sdk.CatalogModel
	for _, entry := range catalog.entries {
		if entry["provider"] == "fixture-codex" {
			models, _ = entry["models"].([]sdk.CatalogModel)
		}
	}
	if len(models) != 1 || models[0].ID != "selected-codex" || models[0].Provider != "fixture-codex" {
		t.Fatalf("targeted refresh lost selected launcher identity: %#v", models)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	assertNoProbes()
}

func TestProviderCoordinationDoesNotStallOrLoseUnrelatedResults(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	sink := attachTestBroadcastClient(t, srv)
	srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{
		{"provider": "pi", "value": "old-pi"}, {"provider": "codex", "value": "old-codex"},
	}})
	piStarted := make(chan struct{})
	releasePi := make(chan struct{})
	defer close(releasePi)
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		if id == "pi" {
			close(piStarted)
			<-releasePi
		}
		return fixtureProviderCatalog(id, "new-"+id)
	}
	piDone := make(chan struct{})
	go func() {
		defer close(piDone)
		srv.pushProviderSnapshot(context.Background(), nil, []string{"pi"}, "")
	}()
	awaitCatalogSignal(t, piStarted)
	codexDone := make(chan struct{})
	go func() {
		defer close(codexDone)
		srv.pushProviderSnapshot(context.Background(), nil, []string{"codex"}, "")
	}()
	awaitCatalogSignal(t, codexDone)
	if got := catalogValues(srv.cachedProviderCatalog("")); !reflect.DeepEqual(got, map[string]string{"pi": "old-pi", "codex": "new-codex"}) {
		t.Fatalf("while Pi blocked: %v", got)
	}
	releasePi <- struct{}{}
	awaitCatalogSignal(t, piDone)
	if got := catalogValues(srv.cachedProviderCatalog("")); !reflect.DeepEqual(got, map[string]string{"pi": "new-pi", "codex": "new-codex"}) {
		t.Fatalf("concurrent merge lost updates: %v", got)
	}
	frames := decodeRecordedMessages(t, sink)
	var published []string
	for _, frame := range frames {
		message := frame["message"].(map[string]any)
		if message["type"] != "providers_snapshot_update" {
			continue
		}
		payload := message["payload"].(map[string]any)
		for _, raw := range payload["entries"].([]any) {
			published = append(published, raw.(map[string]any)["value"].(string))
		}
	}
	if !reflect.DeepEqual(published, []string{"new-codex", "new-pi"}) {
		t.Fatalf("publication order = %v", published)
	}
}

func TestProviderScheduleServerFiltersOnDemandAndDisabledProviders(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	catalog := &providerCatalog{entries: []map[string]any{
		{"provider": "pi", "enabled": true},
		{"provider": "codex", "enabled": true},
		{"provider": "optional-acp", "enabled": true},
		{"provider": "claude", "enabled": false},
	}}
	cfg := map[string]any{"providers": map[string]any{"optional-acp": map[string]any{"extends": "acp"}}}
	if got := srv.backgroundProviderCatalogIDs(catalog, cfg); !reflect.DeepEqual(got, []string{"pi", "codex"}) {
		t.Fatalf("participants=%v", got)
	}
}

func TestProviderCatalogManualRefreshResetsOnlyRequestedProvider(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	cfg := srv.store.LoadDaemonConfig()
	entries := providersFromConfig(cfg)
	for _, id := range []string{"pi", "codex"} {
		entries[id].(map[string]any)["enabled"] = true
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	clock := &catalogScheduleClock{now: time.Unix(0, 0)}
	started := make(chan string, 5)
	release := make(chan struct{})
	defer close(release)
	srv.providerCatalogSchedule = newProviderRefreshSchedule(srv.backgroundContext(), 30*time.Minute, clock, func(_ context.Context, id string) { started <- id; <-release })
	srv.notifyProviderCatalogRefresh()
	clock.advance(20 * time.Minute)
	srv.recordProviderCatalogRefresh([]string{"pi"})
	clock.advance(10 * time.Minute)
	if id := <-started; id != "codex" {
		t.Fatalf("expected non-reset provider codex, got %s", id)
	}
}

func TestProviderCoordinationWarmupDoesNotOverlapActiveProvider(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	started := make(chan struct{})
	joined := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	srv.providerCatalogWaitStarted = func() { close(joined) }
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		if only[0] != "pi" {
			return fixtureProviderCatalog(only[0], "independent")
		}
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return fixtureProviderCatalog("pi", "new")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"pi"})
	}()
	awaitCatalogSignal(t, started)
	if !srv.startProviderCatalogBuild("") {
		t.Fatal("active provider blocked unrelated warmup work")
	}
	awaitCatalogSignal(t, joined)
	release <- struct{}{}
	awaitCatalogSignal(t, done)
	srv.providerCatalogBuildWg.Wait()
	if calls.Load() != 1 {
		t.Fatal("warmup duplicated an active provider probe")
	}
}

func TestProviderCoordinationRejectsRetiredPublication(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	sink := attachTestBroadcastClient(t, srv)
	old := fixtureProviderCatalog("pi", "obsolete")
	srv.storeProviderCatalog("", old)
	srv.invalidateProviderCatalogs()
	if srv.broadcastProviderSnapshot(nil, "") {
		t.Fatal("retired catalog published after invalidation")
	}
	if sink.count() != 0 {
		t.Fatal("retired catalog reached a client")
	}
}

func TestProviderCoordinationBackgroundKeepsLastGood(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	good := fixtureProviderCatalog("pi", "last-good")
	srv.storeProviderCatalog("", good)
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		return &providerCatalog{entries: []map[string]any{{"provider": "pi", "status": "unavailable", "error": "temporary failure"}}}
	}
	srv.refreshBackgroundProviderCatalog(context.Background(), "pi")
	if got := srv.cachedProviderCatalog("").entries[0]; !reflect.DeepEqual(got, good.entries[0]) {
		t.Fatalf("background failure replaced last good: %v", got)
	}
}

func TestProviderCoordinationCanceledJoinDoesNotCancelOwner(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	started := make(chan struct{})
	joined := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	srv.providerCatalogWaitStarted = func() { close(joined) }
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls.Add(1)
		close(started)
		<-release
		return fixtureProviderCatalog("pi", "new")
	}
	ownerDone := make(chan struct{})
	go func() {
		defer close(ownerDone)
		srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"pi"})
	}()
	awaitCatalogSignal(t, started)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waiterDone := make(chan struct{})
	go func() { defer close(waiterDone); srv.rebuildProviderCatalogFor(ctx, nil, "", []string{"pi"}) }()
	awaitCatalogSignal(t, joined)
	cancel()
	awaitCatalogSignal(t, waiterDone)
	release <- struct{}{}
	awaitCatalogSignal(t, ownerDone)
	if calls.Load() != 1 || catalogValues(srv.cachedProviderCatalog(""))["pi"] != "new" {
		t.Fatal("canceling a join discarded or duplicated the owner's result")
	}
}

func TestProviderCoordinationShutdownCancelsWorkAndRejectsLateResults(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	var closeOnce sync.Once
	closeServer := func() {
		closeOnce.Do(func() {
			if err := srv.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	defer closeServer()
	sink := attachTestBroadcastClient(t, srv)
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		calls.Add(1)
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return fixtureProviderCatalog("pi", "late")
	}
	done := make(chan struct{})
	go func() { defer close(done); srv.pushProviderSnapshot(context.Background(), nil, []string{"pi"}, "") }()
	awaitCatalogSignal(t, started)
	closed := make(chan struct{})
	go func() { defer close(closed); closeServer() }()
	awaitCatalogSignal(t, canceled)
	if srv.startProviderCatalogBuild("") {
		t.Fatal("shutdown admitted new work")
	}
	if _, current := srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"codex"}); current {
		t.Fatal("shutdown committed a refresh")
	}
	select {
	case <-closed:
		t.Fatal("Close did not wait for the running probe")
	default:
	}
	release <- struct{}{}
	awaitCatalogSignal(t, done)
	awaitCatalogSignal(t, closed)
	if calls.Load() != 1 || sink.count() != 0 || srv.cachedProviderCatalog("") != nil {
		t.Fatal("late probe published or additional work started during shutdown")
	}
}

func TestProviderCoordinationJoinsSameProvider(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	started := make(chan struct{})
	joined := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	srv.providerCatalogWaitStarted = func() { close(joined) }
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, _ []string) *providerCatalog {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return fixtureProviderCatalog("pi", "new")
	}
	first := make(chan struct{})
	go func() {
		defer close(first)
		srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"pi"})
	}()
	awaitCatalogSignal(t, started)
	second := make(chan struct{})
	go func() {
		defer close(second)
		srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"pi"})
	}()
	awaitCatalogSignal(t, joined)
	release <- struct{}{}
	awaitCatalogSignal(t, first)
	awaitCatalogSignal(t, second)
	if got := calls.Load(); got != 1 {
		t.Fatalf("joined refresh ran %d probes", got)
	}
}

func TestProviderCoordinationInvalidationOvertakesRunningAndQueuedWork(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	started := make(chan struct{})
	queued := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	var oldCalls atomic.Int32
	srv.providerCatalogWaitStarted = func() { close(queued) }
	srv.providerCatalogBuilder = func(_ context.Context, cfg map[string]any, _ string, only []string) *providerCatalog {
		if only[0] != "pi" {
			return fixtureProviderCatalog(only[0], "independent")
		}
		if cfg["generation"] == "old" {
			if oldCalls.Add(1) == 1 {
				close(started)
				<-release
			}
			return fixtureProviderCatalog("pi", "obsolete")
		}
		return fixtureProviderCatalog("pi", "replacement")
	}
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		srv.rebuildProviderCatalogFor(context.Background(), map[string]any{"generation": "old"}, "", nil)
	}()
	awaitCatalogSignal(t, started)
	queuedDone := make(chan struct{})
	go func() {
		defer close(queuedDone)
		srv.rebuildProviderCatalogFor(context.Background(), map[string]any{"generation": "old"}, "", []string{"pi"})
	}()
	awaitCatalogSignal(t, queued)
	srv.invalidateProviderCatalogs()
	awaitCatalogSignal(t, queuedDone)
	if oldCalls.Load() != 1 {
		t.Fatal("obsolete queued configuration was probed")
	}
	replacementDone := make(chan struct{})
	go func() {
		defer close(replacementDone)
		srv.rebuildProviderCatalogFor(context.Background(), map[string]any{"generation": "new"}, "", []string{"pi"})
	}()
	// A retired probe keeps its capacity until the adapter exits; its result still cannot win.
	release <- struct{}{}
	awaitCatalogSignal(t, oldDone)
	awaitCatalogSignal(t, replacementDone)
	if got := catalogValues(srv.cachedProviderCatalog(""))["pi"]; got != "replacement" {
		t.Fatalf("retired build replaced new configuration: %q", got)
	}
}
