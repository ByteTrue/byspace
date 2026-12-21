package server

import (
	"bytes"
	"context"
	"os"
	"sync"
	"testing"
	"testing/synctest"
)

// A catalog build probes provider CLIs and rewrites the catalog it caches. A daemon that has
// closed starts none: its probes would outlive it.
func TestProviderCatalogBuildIsRefusedOnceTheServerHasClosed(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	srv.providerCatalogBuilder = func(_ context.Context, cfg map[string]any, _ string, _ []string) *providerCatalog {
		return srv.buildCatalog(cfg, nil)
	}
	if !srv.startProviderCatalogBuild("") {
		t.Fatal("normal warmup did not start")
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	// A workspace scope, so no build New started is still holding the marker: the host scope
	// is built at construction and stops on its own schedule.
	cwd := t.TempDir()
	if srv.startProviderCatalogBuild(cwd) {
		t.Fatal("a catalog build started after the server closed")
	}
	srv.providerCatalogMu.Lock()
	building := srv.providerCatalogRefreshing[providerCatalogKey(cwd)] != nil
	srv.providerCatalogMu.Unlock()
	if building {
		t.Fatal("the refused build left the scope marked as building")
	}
}

func TestProviderCatalogCloseWaitsForInFlightBuild(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	synctest.Test(t, func(t *testing.T) {
		started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var began, stopped, released sync.Once
		defer released.Do(func() { close(release) })
		srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
			began.Do(func() { close(started) })
			<-ctx.Done()
			stopped.Do(func() { close(canceled) })
			<-release
			return fixtureProviderCatalog(only[0], "late")
		}
		if !srv.startProviderCatalogBuild("") {
			t.Fatal("normal warmup did not start")
		}
		<-started
		closed := make(chan error, 1)
		go func() { closed <- srv.Close() }()
		<-canceled
		synctest.Wait()
		srv.providerCatalogMu.Lock()
		cacheClosed := srv.providerCatalogCacheClosed
		srv.providerCatalogMu.Unlock()
		if !cacheClosed {
			t.Fatal("probe canceled before the catalog cache closed")
		}
		select {
		case err := <-closed:
			t.Fatalf("Close returned while a canceled probe was still running: %v", err)
		default:
		}
		released.Do(func() { close(release) })
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}

// A build that is still running when the daemon closes cannot write the catalog cache any more:
// Close closes the cache first, so the file stays as the last committed catalog left it.
func TestProviderCatalogBuildCannotWriteTheCacheAfterClose(t *testing.T) {
	// Install the controlled builder before starting the same warmup path used by New. The
	// constructor's automatic launch is deferred, not omitted, so Close still races real work.
	srv := newCoordinatedCatalogServer(t)
	synctest.Test(t, func(t *testing.T) {
		cfg := srv.store.LoadDaemonConfig()
		if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), srv.buildCatalog(cfg, nil)) {
			t.Fatal("the initial catalog commit was refused before warmup")
		}
		cachePath := providerCatalogCachePath(srv.homeDir)
		before, err := os.ReadFile(cachePath)
		if err != nil {
			t.Fatal(err)
		}
		started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var began, stopped, released sync.Once
		defer released.Do(func() { close(release) })
		srv.providerCatalogBuilder = func(ctx context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
			began.Do(func() { close(started) })
			<-ctx.Done()
			stopped.Do(func() { close(canceled) })
			<-release
			return fixtureProviderCatalog(only[0], "late")
		}
		if !srv.startProviderCatalogBuild("") {
			t.Fatal("normal warmup did not start")
		}
		<-started
		closed := make(chan error, 1)
		go func() { closed <- srv.Close() }()
		<-canceled
		synctest.Wait()
		srv.providerCatalogMu.Lock()
		cacheClosed := srv.providerCatalogCacheClosed
		srv.providerCatalogMu.Unlock()
		if !cacheClosed {
			t.Fatal("cache was not frozen before cancellation")
		}
		if srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), srv.buildCatalog(cfg, nil)) {
			t.Fatal("a commit was accepted while shutdown waited for the running probe")
		}
		srv.invalidateProviderCatalogs()
		atBarrier, err := os.ReadFile(cachePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, atBarrier) {
			t.Fatal("shutdown changed the committed cache before the probe finished")
		}
		released.Do(func() { close(release) })
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), srv.buildCatalog(cfg, nil)) {
			t.Fatal("a completed build published after Close")
		}
		srv.invalidateProviderCatalogs()
		after, err := os.ReadFile(cachePath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("a late probe or post-close commit rewrote the catalog cache")
		}
	})
}
