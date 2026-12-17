package skills

import (
	"errors"
	"os"
	"path/filepath"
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
	saved := filepath.Join(dir, "original")
	next := filepath.Join(dir, "next")
	for file, content := range map[string]string{path: "editor save", saved: "old", next: "update"} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := replaceSnapshot(path, saved, next, []byte("update"), []byte("old"), 0o600); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected occupied destination: %v", err)
	}
	for file, want := range map[string]string{path: "editor save", saved: "old"} {
		if got, err := os.ReadFile(file); err != nil || string(got) != want {
			t.Fatalf("%s: got %q: %v", file, got, err)
		}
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
