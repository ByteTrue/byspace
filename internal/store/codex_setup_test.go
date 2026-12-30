package store

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexSetupAtomicAndScoped(t *testing.T) {
	a, b := New(t.TempDir()), New(t.TempDir())
	configureInstance(t, a, "peer", "codex")
	initial, _, err := a.ReadCodexSetup("codex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(a.core.homeDir, "provider-instances")); !os.IsNotExist(err) {
		t.Fatal("read created state")
	}
	initial.Mode = "managed"
	initial.Source = "api_key"
	first, second := rand.Text(), rand.Text()
	allow := func() bool { return true }
	if err := a.SaveCodexSetup("codex", initial, &first, false, allow); err != nil {
		t.Fatal(err)
	}
	current, home, err := New(a.core.homeDir).ReadCodexSetup("codex")
	if err != nil || !current.Present || home == "" {
		t.Fatal("setup did not survive reload")
	}
	for _, target := range []struct {
		host *Store
		id   string
	}{{a, "peer"}, {b, "codex"}} {
		other, _, err := target.host.ReadCodexSetup(target.id)
		if err != nil || other.Present || other.Mode != "default" {
			t.Fatal("foreign setup")
		}
		other.Mode = "managed"
		if err := target.host.SaveCodexSetup(target.id, other, nil, false, allow); err != nil {
			t.Fatal(err)
		}
		_, otherHome, err := target.host.ReadCodexSetup(target.id)
		if err != nil || otherHome == home || otherHome == "" {
			t.Fatal("shared managed directory")
		}
	}
	current.BaseURL = "https://changed.invalid"
	a.core.writeFile = func(string, []byte, os.FileMode) error { return errors.New("full") }
	if err := a.SaveCodexSetup("codex", current, &second, false, allow); err == nil {
		t.Fatal("write should fail")
	}
	a.core.writeFile = nil
	check := func(want string) CodexSetup {
		state, _, err := a.ReadCodexSetup("codex")
		if err != nil || state.BaseURL != "" {
			t.Fatal("changed endpoint")
		}
		applied := false
		err = a.ApplyCodexSetup("codex", state.CredentialPresence, func(path, value string) error {
			applied = true
			if value != want || path != home {
				t.Fatal("wrong credential or directory")
			}
			return nil
		})
		if (err == nil) != (want != "") || applied != (want != "") {
			t.Fatal("missing key did not block launch")
		}
		return state
	}
	current = check(first)
	if err := a.SaveCodexSetup("codex", current, &second, false, allow); err != nil {
		t.Fatal(err)
	}
	current = check(second)
	if err := a.SaveCodexSetup("codex", current, nil, true, allow); err != nil {
		t.Fatal(err)
	}
	check("")
}
