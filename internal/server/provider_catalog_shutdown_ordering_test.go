package server

import (
	"bytes"
	"context"
	"os"
	"sync"
	"testing"
)

// Reproduce the two orderings behind the old shutdown test: a normal warmup can reject
// an older forced ticket and can change the file before Close begins. Neither is a late write.
func TestProviderCatalogWarmupCanCommitBeforeClose(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	cfg := srv.store.LoadDaemonConfig()
	if !srv.commitProviderCatalog("", srv.beginProviderCatalogBuild(), srv.buildCatalog(cfg, nil)) {
		t.Fatal("initial catalog was not committed")
	}
	path := providerCatalogCachePath(srv.homeDir)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	staleTicket := srv.beginProviderCatalogBuild()
	started, release := make(chan struct{}), make(chan struct{})
	var began, released sync.Once
	defer released.Do(func() { close(release) })
	srv.providerCatalogBuilder = func(_ context.Context, _ map[string]any, _ string, only []string) *providerCatalog {
		began.Do(func() { close(started) })
		<-release
		return fixtureProviderCatalog(only[0], "warmup")
	}
	if !srv.startProviderCatalogBuild("") {
		t.Fatal("normal warmup did not start")
	}
	awaitCatalogSignal(t, started)
	released.Do(func() { close(release) })
	srv.providerCatalogBuildWg.Wait()
	if srv.commitProviderCatalog("", staleTicket, srv.buildCatalog(cfg, nil)) {
		t.Fatal("warmup did not retire the older forced commit")
	}
	atClose, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, atClose) {
		t.Fatal("warmup did not publish before Close")
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(atClose, after) {
		t.Fatal("shutdown changed the last pre-close catalog")
	}
}
