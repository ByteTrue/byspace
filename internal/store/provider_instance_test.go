package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func configureInstance(t *testing.T, st *Store, id, base string) {
	t.Helper()
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{id: map[string]any{"extends": base}}}); err != nil {
		t.Fatal(err)
	}
}

func instancePath(t *testing.T, st *Store, id string) (ProviderInstance, string) {
	t.Helper()
	instance, err := st.ProviderInstance(id)
	if err != nil {
		t.Fatal(err)
	}
	var path string
	if err := instance.WithDirectory(func(dir string) error { path = dir; return nil }); err != nil {
		t.Fatal(err)
	}
	return instance, path
}

func TestProviderInstanceRemovalAndReuse(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	configureInstance(t, st, "work", "codex")
	old, path := instancePath(t, st, "work")
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"work": map[string]any{"label": "New"}}}); err != nil {
		t.Fatal(err)
	}
	if _, got := instancePath(t, New(home), "work"); got != path {
		t.Fatal("rename lost state")
	}
	st.core.writeFile = func(string, []byte, os.FileMode) error { return errors.New("full") }
	remove := map[string]any{"removeProviders": []string{"work"}}
	if _, err := st.SaveDaemonConfigChecked(remove); err == nil {
		t.Fatal("removal reported success on failed write")
	}
	st.core.writeFile = nil
	if _, got := instancePath(t, New(home), "work"); got != path {
		t.Fatal("failed removal lost state")
	}
	if _, err := st.SaveDaemonConfigChecked(remove); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("empty owned directory not retired")
	}
	configureInstance(t, st, "work", "codex")
	if _, got := instancePath(t, st, "work"); got == path {
		t.Fatal("replacement reused state")
	}
	if err := old.WithDirectory(func(string) error { t.Fatal("stale owner entered replacement"); return nil }); err == nil {
		t.Fatal("stale owner was valid")
	}
}

func TestProviderInstanceFirstUseRetryAndConcurrentHomes(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	st := New(a)
	configureInstance(t, st, "work", "claude")
	configureInstance(t, st, "peer", "claude")
	configureInstance(t, New(b), "work", "claude")
	st.core.writeFile = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	if _, err := st.ProviderInstance("work"); err == nil {
		t.Fatal("failed ownership write succeeded")
	}
	if entries, err := os.ReadDir(filepath.Join(a, "provider-instances")); err != nil || len(entries) != 0 {
		t.Fatal("failed write left unowned directory")
	}
	st.core.writeFile = nil
	type outcome struct {
		path string
		err  error
	}
	start := make(chan struct{})
	results := make(chan outcome, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			instance, err := New(a).ProviderInstance("work")
			var path string
			if err == nil {
				err = instance.WithDirectory(func(dir string) error { path = dir; return nil })
			}
			results <- outcome{path, err}
		})
	}
	close(start)
	wg.Wait()
	close(results)
	_, path := instancePath(t, st, "work")
	for result := range results {
		if result.err != nil || result.path != path {
			t.Fatal("first use split ownership")
		}
	}
	_, peer := instancePath(t, st, "peer")
	_, other := instancePath(t, New(b), "work")
	if peer == path || other == path || !strings.HasPrefix(other, b+string(os.PathSeparator)) {
		t.Fatal("sibling or host shared private state")
	}
}

func TestProviderInstanceRejectsAmbiguousRetirement(t *testing.T) {
	for _, scenario := range []string{"missing", "mismatch", "history", "replacement"} {
		t.Run(scenario, func(t *testing.T) {
			st := New(t.TempDir())
			configureInstance(t, st, "work", "claude")
			instance, path := instancePath(t, st, "work")
			marker := filepath.Join(path, ".owner")
			var err error
			switch scenario {
			case "missing":
				err = os.Remove(marker)
			case "mismatch":
				err = os.WriteFile(marker, []byte(strings.Repeat("A", 26)), 0600)
			case "history":
				err = os.WriteFile(filepath.Join(path, "history"), []byte("preserve"), 0600)
			case "replacement":
				if err = os.Rename(path, path+"-moved"); err == nil {
					err = os.Mkdir(path, 0700)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario != "history" && instance.WithDirectory(func(string) error { t.Fatal("adopted foreign directory"); return nil }) == nil {
				t.Fatal("invalid marker accepted")
			}
			if _, err := st.SaveDaemonConfigChecked(map[string]any{"removeProviders": []string{"work"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("unproven data deleted")
			}
			if scenario == "history" {
				if data, err := os.ReadFile(filepath.Join(path, "history")); err != nil || string(data) != "preserve" {
					t.Fatal("history changed")
				}
			}
		})
	}
}

func TestProviderInstanceConcurrentRetirement(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	configureInstance(t, st, "work", "claude")
	old, path := instancePath(t, st, "work")
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 2)
	go func() {
		done <- old.WithDirectory(func(dir string) error { close(started); <-release; _, err := os.Stat(dir); return err })
	}()
	<-started
	go func() {
		writer := New(home)
		_, err := writer.SaveDaemonConfigChecked(map[string]any{"removeProviders": []string{"work"}})
		if err == nil {
			_, err = writer.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"work": map[string]any{"extends": "claude"}}})
		}
		done <- err
	}()
	close(release)
	if err := errors.Join(<-done, <-done); err != nil {
		t.Fatal(err)
	}
	if _, got := instancePath(t, st, "work"); got == path {
		t.Fatal("retirement reused private state")
	}
	if old.WithDirectory(func(string) error { t.Fatal("stale owner entered new state"); return nil }) == nil {
		t.Fatal("stale generation accepted")
	}
}

func TestProviderInstanceRetirementPreservesExplicitHome(t *testing.T) {
	st := New(t.TempDir())
	configureInstance(t, st, "work", "codex")
	_, path := instancePath(t, st, "work")
	if err := st.SaveDaemonConfig(map[string]any{"providers": map[string]any{"work": map[string]any{"env": map[string]any{"CODEX_HOME": path}}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDaemonConfig(map[string]any{"removeProviders": []string{"work"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, ".owner")); err != nil {
		t.Fatal("removed a directory explicitly selected as an account home")
	}
}

func TestProviderInstanceCopiedMarkerCannotAuthorizeForeignDirectory(t *testing.T) {
	st := New(t.TempDir())
	configureInstance(t, st, "work", "claude")
	owner, dir := instancePath(t, st, "work")
	path := filepath.Join(dir, ".owner")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := owner.WithDirectory(func(string) error { return nil }); err == nil {
		t.Error("copied proof adopted a foreign directory")
	}
	if err := st.SaveDaemonConfig(map[string]any{"removeProviders": []string{"work"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("destroyed foreign directory with copied marker")
	}
}

func TestProviderInstanceBaseReplacementAndSibling(t *testing.T) {
	st := New(t.TempDir())
	configureInstance(t, st, "work", "claude")
	configureInstance(t, st, "peer", "claude")
	old, path := instancePath(t, st, "work")
	sibling, siblingDir := instancePath(t, st, "peer")
	configureInstance(t, st, "work", "codex")
	current, dir := instancePath(t, st, "work")
	if old.Generation() == current.Generation() || path == dir {
		t.Fatal("replacement inherited a generation")
	}
	if old.WithDirectory(func(string) error { t.Fatal("old owner accessed replacement"); return nil }) == nil {
		t.Fatal("stale owner was accepted")
	}
	if err := sibling.WithDirectory(func(dir string) error {
		if dir != siblingDir {
			t.Fatal("sibling moved")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
