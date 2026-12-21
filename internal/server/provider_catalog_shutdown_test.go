package server

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"
)

// A catalog build probes provider CLIs and rewrites the catalog it caches. A daemon that has
// closed starts none: its probes would outlive it.
func TestProviderCatalogBuildIsRefusedOnceTheServerHasClosed(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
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
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	srv.providerCatalogBuilder = func(_ context.Context, cfg map[string]any, _ string, only []string) *providerCatalog {
		if only[0] != "pi" {
			return fixtureProviderCatalog(only[0], "independent")
		}
		close(started)
		<-release
		return srv.buildCatalog(cfg, nil)
	}
	if !srv.startProviderCatalogBuild("") {
		t.Fatal("catalog build did not start")
	}
	<-started

	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	deadline := time.After(2 * time.Second)
	for {
		srv.providerCatalogMu.Lock()
		cacheClosed := srv.providerCatalogCacheClosed
		srv.providerCatalogMu.Unlock()
		if cacheClosed {
			break
		}
		select {
		case err := <-closed:
			t.Fatalf("Close returned before closing the catalog cache: %v", err)
		case <-deadline:
			t.Fatal("Close did not begin shutting down the catalog cache")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	select {
	case err := <-closed:
		t.Fatalf("Close returned before the in-flight catalog build finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

// A build that is still running when the daemon closes cannot write the catalog cache any more:
// Close closes the cache first, so the file stays as the last committed catalog left it.
func TestProviderCatalogBuildCannotWriteTheCacheAfterClose(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	homeDir := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	cfg := srv.store.LoadDaemonConfig()
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), srv.buildCatalog(cfg, nil)) {
		t.Fatal("the first commit was refused")
	}
	cachePath := providerCatalogCachePath(homeDir)
	before, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("the first commit wrote no cache: %v", err)
	}

	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), srv.buildCatalog(cfg, nil)) {
		t.Fatal("a completed build published after Close")
	}

	srv.invalidateProviderCatalogs()
	after, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("the cache disappeared: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("a commit after Close rewrote the catalog cache")
	}
}
