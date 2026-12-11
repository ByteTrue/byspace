package server

import (
	"bytes"
	"os"
	"testing"
)

// A catalog build probes provider CLIs and rewrites the catalog it caches. A daemon that has
// closed starts none: its probes would outlive it.
func TestProviderCatalogBuildIsRefusedOnceTheServerHasClosed(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(Options{HomeDir: t.TempDir(), Version: "test"})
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
	building := srv.providerCatalogBuilding[providerCatalogKey(cwd)]
	srv.providerCatalogMu.Unlock()
	if building {
		t.Fatal("the refused build left the scope marked as building")
	}
}

// A build that is still running when the daemon closes cannot write the catalog cache any more:
// Close closes the cache first, so the file stays as the last committed catalog left it.
func TestProviderCatalogBuildCannotWriteTheCacheAfterClose(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	homeDir := t.TempDir()
	srv, err := New(Options{HomeDir: homeDir, Version: "test"})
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
