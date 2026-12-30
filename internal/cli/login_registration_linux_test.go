package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestOfflineServiceRejectsDamagedConfig(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("BYSPACE_HOME", root)
	t.Setenv("BYSPACE_HOST", "127.0.0.1:1")
	t.Setenv("BYSPACE_NO_LOGIN_REGISTRATION", "")
	t.Setenv("BYSPACE_DEV_MODE", "")
	run := func(verb string) int {
		var out, stderr bytes.Buffer
		code := Main("test", []string{"daemon", verb}, &out, &stderr)
		t.Log(verb, code, stderr.String())
		return code
	}
	if run("install-service") != 0 {
		t.Fatal("seed")
	}
	entries, err := filepath.Glob(filepath.Join(root, "autostart", "*.desktop"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries %v %v", entries, err)
	}
	path := entries[0]
	cfg := filepath.Join(root, "config.json")
	for _, broken := range []string{`{"extra":42,`, ""} {
		target := cfg
		if broken == "" {
			if err := os.Remove(cfg); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(cfg, 0700); err != nil {
				t.Fatal(err)
			}
			target = filepath.Join(cfg, "sentinel")
			broken = "unreadable as file"
		}
		if err := os.WriteFile(target, []byte(broken), 0600); err != nil {
			t.Fatal(err)
		}
		for _, verb := range []string{"uninstall-service", "install-service"} {
			if verb == "uninstall-service" {
				if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if run(verb) != 1 {
				t.Errorf("%s accepted damaged config", verb)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != broken {
				t.Errorf("config changed %q %v", data, err)
			}
			data, err := os.ReadFile(path)
			if verb == "install-service" && !os.IsNotExist(err) || verb == "uninstall-service" && (err != nil || string(data) != "custom") {
				t.Errorf("%s changed registration %q %v", verb, data, err)
			}
		}
	}
}

func TestServiceAcrossDaemonStart(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("BYSPACE_HOME", "ambiguous")
	t.Setenv("BYSPACE_HOST", "127.0.0.1:1")
	t.Setenv("BYSPACE_NO_LOGIN_REGISTRATION", "")
	t.Setenv("BYSPACE_DEV_MODE", "")
	t.Chdir(root)
	run := func(t *testing.T, verb, dir string, want int) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := Main("test", []string{"daemon", verb, "--home", dir}, &out, &stderr)
		if code != want || want != 0 && !strings.Contains(stderr.String(), "late write") {
			t.Fatalf("%s: %d %s", verb, code, stderr.String())
		}
	}
	read := func(t *testing.T, path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	entry := func(dir string) string {
		e, err := daemon.DescribeLoginRegistration(dir)
		if err != nil || !strings.HasPrefix(e.Location, filepath.Join(root, "autostart")+"/") {
			t.Fatalf("entry %v %v", e, err)
		}
		return e.Location
	}
	sibling := filepath.Join(root, "sibling")
	run(t, "install-service", sibling, 0)
	other := entry(sibling)
	siblingCfg := filepath.Join(sibling, "config.json")
	otherEntry, otherCfg := read(t, other), read(t, siblingCfg)
	dir := filepath.Join(root, "target")
	run(t, "install-service", "target", 0)
	path := entry(dir)
	installed := read(t, path)
	if !strings.Contains(installed, dir) {
		t.Fatal(installed)
	}
	run(t, "install-service", dir, 0)
	if read(t, path) != installed {
		t.Fatal("repeat changed registration")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	start := func(t *testing.T) *registrationDaemon {
		t.Helper()
		d := startRegistrationDaemonAt(t, dir)
		d.srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
			return daemon.SetLoginRegistration(dir, enabled, persist)
		})
		return d
	}
	t.Run("running", func(t *testing.T) {
		d := start(t)
		if err := d.srv.ApplyStartAtLogin(); err != nil || read(t, path) != installed {
			t.Fatalf("startup: %v", err)
		}
		if err := os.WriteFile(path, []byte("custom"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(dir, "config.json")
		before := read(t, cfg)
		d.srv.Store().SetAtomicWriter(func(string, []byte, os.FileMode) error { return errors.New("late write") })
		run(t, "uninstall-service", dir, 1)
		d.srv.Store().SetAtomicWriter(nil)
		if read(t, path) != "custom" || read(t, cfg) != before {
			t.Fatal("daemon lost prior state")
		}
		for range 2 {
			run(t, "uninstall-service", dir, 0)
		}
	})
	if err := os.WriteFile(path, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	d := start(t)
	if err := d.srv.ApplyStartAtLogin(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || store.New(dir).LoadDaemonConfig()["startAtLogin"] != false {
		t.Fatal("still registered")
	}
	if read(t, other) != otherEntry || read(t, siblingCfg) != otherCfg {
		t.Fatal("sibling changed")
	}
}
