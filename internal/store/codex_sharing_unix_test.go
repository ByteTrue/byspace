//go:build unix

package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexSetupSharing(t *testing.T) {
	root, source := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", source)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(source, "AGENTS.md"), []byte("instructions"), 0600))
	must(os.Mkdir(filepath.Join(source, "skills"), 0700))
	must(os.Mkdir(filepath.Join(source, "rules"), 0700))
	configureInstance(t, New(root), "peer", "codex")
	allow := func() bool { return true }
	save := func(id string, share bool) error {
		s := New(root)
		setup, _, err := s.ReadCodexSetup(id)
		must(err)
		setup.Mode = "managed"
		setup.Share = share
		return s.SaveCodexSetup(id, setup, nil, false, allow)
	}
	launch := func(id string, share bool) string {
		s := New(root)
		setup, home, err := s.ReadCodexSetup(id)
		must(err)
		if setup.Share != share {
			t.Fatal("wrong preference after reload")
		}
		must(s.ApplyCodexSetup(id, setup.CredentialPresence, func(string, string) error { return nil }))
		for _, name := range []string{"AGENTS.md", "skills", "rules"} {
			path := filepath.Join(home, name)
			if share {
				target, err := os.Readlink(path)
				must(err)
				if target != filepath.Join(source, name) {
					t.Fatal("wrong shared target")
				}
			} else if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Fatal("link remained after opt-out")
			}
		}
		return home
	}
	must(save("codex", true))
	must(save("peer", true))
	home := launch("codex", true)
	launch("peer", true)
	local := filepath.Join(home, "local.txt")
	must(os.WriteFile(local, []byte("mine"), 0600))
	s := New(root)
	setup, _, err := s.ReadCodexSetup("codex")
	must(err)
	setup.Share = false
	s.core.writeFile = func(string, []byte, os.FileMode) error { return errors.New("full") }
	if s.SaveCodexSetup("codex", setup, nil, false, allow) == nil {
		t.Fatal("failed write reported success")
	}
	s.core.writeFile = nil
	launch("codex", true)
	must(save("codex", false))
	if _, err := os.Lstat(filepath.Join(home, "skills")); !os.IsNotExist(err) {
		t.Fatal("still shared on save")
	}
	launch("codex", false)
	launch("peer", true)
	must(save("codex", true))
	launch("codex", true)
	replaced := filepath.Join(home, "rules")
	must(os.Remove(replaced))
	must(os.Symlink(filepath.Join(source, "rules"), replaced))
	if save("codex", false) == nil {
		t.Fatal("accepted a same-target replacement")
	}
	for _, name := range []string{"AGENTS.md", "skills", "rules"} {
		_, err := os.Readlink(filepath.Join(home, name))
		must(err)
	}
	for path, want := range map[string]string{local: "mine", filepath.Join(source, "AGENTS.md"): "instructions"} {
		data, err := os.ReadFile(path)
		must(err)
		if string(data) != want {
			t.Fatal("modified user data")
		}
	}
}

func TestCodexSetupUntrackedSharing(t *testing.T) {
	source := t.TempDir()
	t.Setenv("CODEX_HOME", source)
	s := New(t.TempDir())
	setup, _, err := s.ReadCodexSetup("codex")
	if err != nil {
		t.Fatal(err)
	}
	setup.Mode = "managed"
	setup.Share = true
	allow := func() bool { return true }
	if err := s.SaveCodexSetup("codex", setup, nil, false, allow); err != nil {
		t.Fatal(err)
	}
	setup, home, err := s.ReadCodexSetup("codex")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	from, to := filepath.Join(source, "skills"), filepath.Join(home, "skills")
	if err := os.Mkdir(from, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(from, to); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyCodexSetup("codex", setup.CredentialPresence, func(string, string) error { return nil }); err == nil {
		t.Fatal("adopted pre-existing link")
	}
	setup.Share = false
	if err := s.SaveCodexSetup("codex", setup, nil, false, allow); err == nil {
		t.Fatal("accepted untracked link")
	}
	if target, err := os.Readlink(to); err != nil || target != from {
		t.Fatal("modified untracked link")
	}
}
