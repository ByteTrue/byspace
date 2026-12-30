package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScopedDownloadRetargetedJunction(t *testing.T) {
	f := newSessionScopeFixture(t)
	link := filepath.Join(f.dirA, "alias")
	target := filepath.Join(f.dirA, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{target, f.dirB} {
		if err := os.WriteFile(filepath.Join(dir, "entry"), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkoutJunction(t, link, target)
	url := f.downloadURL(t, "alias/entry")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	checkoutJunction(t, link, f.dirB)
	requireDownloadDenied(t, url)
	expectScopedAccessDenied(t, f, map[string]any{"type": "file.download_token.request", "requestId": "outside", "cwd": f.dirA, "path": "alias/entry"})
}

func TestScopedDownloadChangedRootJunction(t *testing.T) {
	f := newSessionScopeFixture(t)
	original := f.dirA
	other := filepath.Join(original, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(original, "entry")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	// Same relative name, same file identity, still inside scope. Only the root changes.
	if err := os.Link(file, filepath.Join(other, "entry")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(f.rootDir, "alias")
	checkoutJunction(t, alias, original)
	url := f.downloadFrom(t, alias, "entry")
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	checkoutJunction(t, alias, other)
	requireDownloadDenied(t, url)
}
