package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublishRejectsInterveningEdit(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		original, replacement []byte
	}{
		{"first install", nil, []byte("new")},
		{"upgrade", []byte("old"), []byte("new")},
		{"restore", []byte("new"), []byte("old")},
		{"remove new file during rollback", []byte("new"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "guide.md")
			if tc.original != nil {
				if err := os.WriteFile(path, tc.original, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// The installer already took its snapshot. An editor saves before publication.
			if err := os.WriteFile(path, []byte("my changes"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Publish(path, tc.replacement, tc.original, 0o600); err == nil {
				t.Error("accepted stale snapshot")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "my changes" {
				t.Fatalf("lost user edit: %q, %v", got, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("unexpected artifacts: %v %v", entries, err)
			}
		})
	}
}

func TestPublishRollbackUsesInstalledMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.md")
	data := []byte("new skill")
	if err := Publish(path, data, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Publish(path, nil, data, 0o644); err != nil {
		t.Fatalf("rollback of new file (requested 0644, actual %04o): %v", info.Mode().Perm(), err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new file remained: %v", err)
	}
}

func TestPublishPreservesConcurrentDestination(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "guide.md")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An editor saves to the original name while the installer holds the snapshot.
	publish := Publisher{link: func(from, to string) error {
		if filepath.Base(from) == "next" && to == path {
			if err := os.WriteFile(path, []byte("editor save"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return os.Link(from, to)
	}}
	err := publish.Publish(path, []byte("update"), []byte("old"), 0o600)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected occupied destination: %v", err)
	}
	saved, findErr := filepath.Glob(filepath.Join(dir, ".byspace-publish-*", "original"))
	if findErr != nil || len(saved) != 1 || !strings.Contains(err.Error(), saved[0]) {
		t.Fatalf("missing recovery path: %v, %v", saved, err)
	}
	for file, want := range map[string]string{path: "editor save", saved[0]: "old"} {
		if got, readErr := os.ReadFile(file); readErr != nil || string(got) != want {
			t.Fatalf("%s: got %q: %v", file, got, readErr)
		}
	}
}

func TestPublishCleanupFailureDoesNotCancelPublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "guide.md")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var retained string
	publish := Publisher{removeSaved: func(name string) error { retained = name; return os.ErrPermission }}
	if err := publish.Publish(path, []byte("new"), []byte("old"), 0o600); err != nil {
		t.Fatalf("installed file would be omitted from rollback: %v", err)
	}
	if got, err := os.ReadFile(retained); err != nil || string(got) != "old" {
		t.Fatalf("missing backup: %q %v", got, err)
	}
	if err := Publish(path, []byte("old"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old" {
		t.Fatalf("rollback: %q %v", got, err)
	}
}

func TestPublishAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "references", "guide.md")
	for _, step := range []struct{ before, after []byte }{{nil, []byte("first")}, {[]byte("first"), []byte("second")}, {[]byte("second"), []byte("first")}, {[]byte("first"), nil}} {
		if err := Publish(path, step.after, step.before, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if step.after == nil {
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rollback: %v", err)
			}
		} else if err != nil || string(got) != string(step.after) {
			t.Fatalf("published %q: %v", got, err)
		}
	}
}
