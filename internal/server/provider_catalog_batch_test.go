package server

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestProviderBatchFullAndWarmupPublishBeforeSlowProviderSettles(t *testing.T) {
	for _, warmup := range []bool{false, true} {
		t.Run(fmt.Sprint(warmup), func(t *testing.T) {
			srv := newCoordinatedCatalogServer(t)
			slowStarted := make(chan struct{})
			fastStarted := make(chan struct{})
			releaseSlow := make(chan struct{})
			releaseFast := make(chan struct{})
			defer close(releaseSlow)
			defer close(releaseFast)
			joined := make(chan struct{})
			var once sync.Once
			srv.providerCatalogWaitStarted = func() { once.Do(func() { close(joined) }) }
			srv.providerCatalogBuilder = func(_ context.Context, cfg map[string]any, _ string, only []string) *providerCatalog {
				if len(only) == 0 { // The old full builder stalled all providers inside this call.
					close(slowStarted)
					<-releaseSlow
					return srv.buildCatalog(cfg, nil)
				}
				id := only[0]
				switch id {
				case "pi":
					close(slowStarted)
					<-releaseSlow
				case "codex":
					close(fastStarted)
					<-releaseFast
				}
				return fixtureProviderCatalog(id, "new-"+id)
			}
			if warmup {
				if !srv.startProviderCatalogBuild("") {
					t.Fatal("warmup did not start")
				}
			} else {
				go srv.rebuildProviderCatalogFor(context.Background(), nil, "", nil)
			}
			awaitCatalogSignal(t, slowStarted)
			awaitCatalogSignal(t, fastStarted)
			partialDone := make(chan struct{})
			go func() {
				defer close(partialDone)
				srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"codex"})
			}()
			awaitCatalogSignal(t, joined)
			releaseFast <- struct{}{}
			awaitCatalogSignal(t, partialDone)
			if got := catalogValues(srv.cachedProviderCatalog(""))["codex"]; got != "new-codex" {
				t.Fatalf("full build stalled the partial refresh: %q", got)
			}
		})
	}
}

func TestProviderBatchHostRefreshUpdatesCachedScopesWithoutProbingOtherProviders(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	workspace := t.TempDir()
	for _, cwd := range []string{"", workspace} {
		srv.storeProviderCatalog(cwd, &providerCatalog{entries: []map[string]any{
			{"provider": "pi", "value": "old-pi"}, {"provider": "codex", "value": "untouched"},
		}})
	}
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, cwd string, only []string) *providerCatalog {
		if !reflect.DeepEqual(only, []string{"pi"}) {
			t.Errorf("targeted host refresh probed unrelated providers: %v", only)
		}
		return fixtureProviderCatalog("pi", "fresh-"+cwd)
	}
	srv.pushProviderSnapshot(context.Background(), nil, []string{"pi"}, "")
	for _, cwd := range []string{"", workspace} {
		if got := catalogValues(srv.cachedProviderCatalog(cwd)); !reflect.DeepEqual(got, map[string]string{"pi": "fresh-" + cwd, "codex": "untouched"}) {
			t.Fatalf("refresh left scope %q stale or touched another provider: %v", cwd, got)
		}
	}
}

func TestProviderBatchDeadlinesStartWhenEachProviderIsAdmitted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newProviderCatalogCacheServer(t.TempDir())
		srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{
			{"provider": "pi", "value": "old-pi"}, {"provider": "codex", "value": "old-codex"},
		}})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan context.Context, 2)
		srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
			started <- ctx
			<-ctx.Done()
			return fixtureProviderCatalog(only[0], "late")
		}
		start := time.Now()
		ownerDone := make(chan struct{})
		go func() {
			defer close(ownerDone)
			srv.rebuildProviderCatalogFor(ctx, nil, "", []string{"pi"})
		}()
		piCtx := <-started
		piDeadline, hasPiDeadline := piCtx.Deadline()
		if !hasPiDeadline || !piDeadline.Equal(start.Add(30*time.Second)) {
			t.Fatalf("first provider deadline = %v, present=%v; want its own 30s budget", piDeadline, hasPiDeadline)
		}
		time.Sleep(10 * time.Second)
		batchDone := make(chan struct{})
		go func() {
			defer close(batchDone)
			srv.rebuildProviderCatalogFor(ctx, nil, "", []string{"pi", "codex"})
		}()
		codexCtx := <-started
		codexDeadline, hasCodexDeadline := codexCtx.Deadline()
		if !hasCodexDeadline || !codexDeadline.Equal(start.Add(40*time.Second)) {
			t.Fatalf("second provider deadline = %v, present=%v; want a fresh 30s budget", codexDeadline, hasCodexDeadline)
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		select {
		case <-ownerDone:
		default:
			t.Fatal("first provider did not settle at its deadline")
		}
		if codexCtx.Err() != nil {
			t.Fatal("first provider deadline canceled an independent provider")
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		select {
		case <-batchDone:
		default:
			t.Fatal("batch did not settle after both provider deadlines")
		}
		if got := catalogValues(srv.cachedProviderCatalog("")); !reflect.DeepEqual(got, map[string]string{"pi": "old-pi", "codex": "old-codex"}) {
			t.Fatalf("expired providers replaced last-good entries: %v", got)
		}
	})
}

// A single refresh must fan out before waiting, just like independent refresh requests.
func TestProviderBatchPublishesFastResultAndJoinsPartialRefresh(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	sink := attachTestBroadcastClient(t, srv)
	srv.storeProviderCatalog("", &providerCatalog{entries: []map[string]any{
		{"provider": "pi", "value": "old-pi"}, {"provider": "codex", "value": "old-codex"},
	}})
	slowStarted := make(chan struct{})
	fastStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	releaseFast := make(chan struct{})
	defer close(releaseSlow)
	defer close(releaseFast)
	joined := make(chan struct{})
	var joinedOnce sync.Once
	srv.providerCatalogWaitStarted = func() { joinedOnce.Do(func() { close(joined) }) }
	srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		id := only[0]
		if id == "pi" {
			close(slowStarted)
			<-releaseSlow
		} else {
			close(fastStarted)
			<-releaseFast
		}
		return fixtureProviderCatalog(id, "new-"+id)
	}
	batchDone := make(chan struct{})
	go func() {
		defer close(batchDone)
		srv.pushProviderSnapshot(context.Background(), nil, []string{"pi", "codex"}, "")
	}()
	awaitCatalogSignal(t, slowStarted)
	awaitCatalogSignal(t, fastStarted)
	partialDone := make(chan struct{})
	go func() {
		defer close(partialDone)
		srv.rebuildProviderCatalogFor(context.Background(), nil, "", []string{"codex"})
	}()
	awaitCatalogSignal(t, joined)
	releaseFast <- struct{}{}
	awaitCatalogSignal(t, partialDone)
	if got := catalogValues(srv.cachedProviderCatalog("")); !reflect.DeepEqual(got, map[string]string{"pi": "old-pi", "codex": "new-codex"}) {
		t.Fatalf("fast result was blocked or lost: %v", got)
	}
	if got := sink.count(); got != 1 {
		t.Fatalf("fast provider published %d frames before slow settled, want 1", got)
	}
	select {
	case <-batchDone:
		t.Fatal("batch returned while slow provider was still running")
	default:
	}
	releaseSlow <- struct{}{}
	awaitCatalogSignal(t, batchDone)
	if got := catalogValues(srv.cachedProviderCatalog("")); !reflect.DeepEqual(got, map[string]string{"pi": "new-pi", "codex": "new-codex"}) {
		t.Fatalf("batch lost a concurrent result: %v", got)
	}
}
