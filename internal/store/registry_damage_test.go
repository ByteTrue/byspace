package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDamagedProjectAndWorkspaceRegistriesAreNotOverwritten(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	projectsPath := filepath.Join(home, "projects", "projects.json")
	workspacesPath := filepath.Join(home, "projects", "workspaces.json")
	for _, damaged := range []string{"{", "null"} {
		writeRawFile(t, projectsPath, damaged)
		writeRawFile(t, workspacesPath, damaged)
		if _, err := st.ListProjects(); err == nil {
			t.Fatalf("ListProjects accepted %q", damaged)
		}
		if _, err := st.ListWorkspaces(); err == nil {
			t.Fatalf("ListWorkspaces accepted %q", damaged)
		}
		if err := st.UpsertProject(ProjectRecord{ProjectID: "prj_x", RootPath: t.TempDir()}); err == nil {
			t.Fatalf("UpsertProject overwrote %q", damaged)
		}
		if _, _, err := st.EnsureWorkspaceForCwd(t.TempDir()); err == nil {
			t.Fatalf("EnsureWorkspaceForCwd overwrote %q", damaged)
		}
		if _, err := st.FindOrCreateProjectForDirectory(t.TempDir()); err == nil {
			t.Fatalf("FindOrCreateProjectForDirectory overwrote %q", damaged)
		}
		if got, err := os.ReadFile(projectsPath); err != nil || string(got) != damaged {
			t.Fatalf("projects registry changed: %q, %v", got, err)
		}
		if got, err := os.ReadFile(workspacesPath); err != nil || string(got) != damaged {
			t.Fatalf("workspaces registry changed: %q, %v", got, err)
		}
	}
}

func TestNullConfigIsNotOverwritten(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	path := filepath.Join(home, "config.json")
	if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"appendSystemPrompt": "x"}); err == nil {
		t.Fatal("SaveDaemonConfigChecked overwrote a null config")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "null" {
		t.Fatalf("null config was overwritten: %q, %v", raw, err)
	}
}

func writeRawFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
