//go:build !windows

package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinkedInstanceDirectoryNotRetired(t *testing.T) {
	for _, part := range []string{"leaf", "parent", "marker"} {
		t.Run(part, func(t *testing.T) {
			st := New(t.TempDir())
			configureInstance(t, st, "work", "claude")
			owner, dir := instancePath(t, st, "work")
			path := dir
			if part == "parent" {
				path = filepath.Dir(dir)
			}
			if part == "marker" {
				path = filepath.Join(dir, ".owner")
			}
			target := path + "-foreign"
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
			if owner.WithDirectory(func(string) error { t.Fatal("followed link"); return nil }) == nil {
				t.Fatal("link accepted")
			}
			if _, err := st.SaveDaemonConfigChecked(map[string]any{"removeProviders": []string{"work"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, ".owner")); err != nil {
				t.Fatal("removed linked state")
			}
		})
	}
}
