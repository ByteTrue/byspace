//go:build windows

package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenCodeNativeUnexpectedExitReapsTree(t *testing.T) {
	pool, ctx := nativeOpenCodeFixture(t, 2)
	dir := t.TempDir()
	pool.env["BYSPACE_TEST_NATIVE_TREE"] = dir
	server, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "root.lock"))
	assertOpenCodeTreeLocked(t, filepath.Join(dir, "child.lock"))
	if err := os.WriteFile(filepath.Join(dir, "exit-root"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.done:
	case <-ctx.Done():
		t.Fatal("owned root was not reaped")
	}
	waitOpenCodeTreeUnlocked(t, filepath.Join(dir, "child.lock"))
}
