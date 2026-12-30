package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestLoginChangeRestoresActualEntryOnFailedSave(t *testing.T) {
	t.Setenv("BYSPACE_DEV_MODE", "")
	for _, tc := range []struct {
		name            string
		enable, present bool
	}{
		{"replace", true, true}, {"create", true, false}, {"remove", false, true}, {"already absent", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := fileLoginStore{dir: t.TempDir(), suffix: ".desktop", render: renderAutostartEntry}
			reg := Registrar{Store: files, Executable: func() (string, error) { return "/new", nil }}
			path := files.path(loginEntryName(dir))
			const prior = "custom entry\nHidden=true\n"
			if tc.present {
				if err := os.WriteFile(path, []byte(prior), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := filepath.Join(dir, "config.json")
			const original = `{"version":1, "daemon":{"startAtLogin":false,"extra":[1,2]},"other":"retain"}`
			if err := os.WriteFile(cfg, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			st := store.New(dir)
			late := errors.New("late save failure")
			st.SetAtomicWriter(func(_ string, _ []byte, _ os.FileMode) error {
				data, err := os.ReadFile(path)
				if tc.enable && (err != nil || !strings.Contains(string(data), "/new")) || !tc.enable && !os.IsNotExist(err) {
					t.Fatal("write did not follow OS change")
				}
				return late
			})
			err := st.SaveWithLogin(map[string]any{"startAtLogin": tc.enable}, func(enabled bool, save func() error) error { return reg.Change(dir, enabled, save) })
			if !errors.Is(err, late) {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(cfg); err != nil || string(data) != original {
				t.Fatalf("config changed: %s %v", data, err)
			}
			data, err := os.ReadFile(path)
			if tc.present {
				if err != nil || string(data) != prior {
					t.Fatalf("lost prior entry: %q %v", data, err)
				}
				if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
					t.Fatalf("permissions: %v %v", info, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected entry: %q %v", data, err)
			}
		})
	}
}

// Model the Windows two-step operation: Run has been replaced when the
// approval update fails. No OS registry calls are made.
type refusedLogin struct {
	*memoryLoginStore
	refusal, restoreFailure error
}

func (s refusedLogin) Put(label string, args []string) error {
	if err := s.memoryLoginStore.Put(label, args); err != nil {
		return err
	}
	s.switchedOff[label] = false
	return s.refusal
}

func (s refusedLogin) Snapshot(label string) (func() error, error) {
	if s.restoreFailure != nil {
		return func() error { return s.restoreFailure }, nil
	}
	return s.memoryLoginStore.Snapshot(label)
}

func TestLoginChangePartialRefusal(t *testing.T) {
	t.Setenv("BYSPACE_DEV_MODE", "")
	for _, failed := range []bool{false, true} {
		dir := t.TempDir()
		label := loginEntryName(dir)
		s := refusedLogin{memoryLoginStore: newMemoryLoginStore(), refusal: errors.New("approval denied")}
		if failed {
			s.restoreFailure = errors.New("undo denied")
		}
		s.entries[label] = []string{"old"}
		s.switchedOff[label] = true
		r := Registrar{Store: s, Executable: func() (string, error) { return "new", nil }}
		cfg := filepath.Join(dir, "config.json")
		const prior = `{"daemon":{"startAtLogin":true,"other":123}}`
		if err := os.WriteFile(cfg, []byte(prior), 0600); err != nil {
			t.Fatal(err)
		}
		err := store.New(dir).SaveWithLogin(map[string]any{"startAtLogin": true}, func(enabled bool, save func() error) error { return r.Change(dir, enabled, save) })
		if !errors.Is(err, s.refusal) {
			t.Fatal(err)
		}
		if data, readErr := os.ReadFile(cfg); readErr != nil || string(data) != prior {
			t.Fatalf("configuration changed %v", readErr)
		}
		if failed {
			if !errors.Is(err, s.restoreFailure) || !strings.Contains(err.Error(), "rerun install-service") {
				t.Fatalf("missing recovery: %v", err)
			}
		} else if !s.switchedOff[label] || strings.Join(s.entries[label], " ") != "old" {
			t.Fatalf("lost disabled entry: %v", s.entries)
		}
	}
}

func TestLoginChangeRestoresLegacyService(t *testing.T) {
	dir := t.TempDir()
	definition := legacyServiceDefinition(dir)
	legacy := installedLegacyService(t, definition)
	target, _ := os.Readlink(legacy.Enabled)
	reg := Registrar{Store: newMemoryLoginStore(), LegacyServices: []LegacyService{legacy}, Supervised: func() bool { return false }}
	late := errors.New("late")
	err := reg.Change(dir, false, func() error {
		if legacyFileExists(t, legacy.Enabled) || legacyFileExists(t, legacy.Definition) {
			t.Fatal("legacy service still present")
		}
		return late
	})
	if !errors.Is(err, late) {
		t.Fatal(err)
	}
	for _, path := range []string{legacy.Definition, legacy.Enabled} {
		if data, err := os.ReadFile(path); err != nil || string(data) != definition {
			t.Fatalf("restore %s: %v", path, err)
		}
	}
	if got, _ := os.Readlink(legacy.Enabled); got != target {
		t.Fatal("legacy link target changed")
	}
}
