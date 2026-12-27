package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestSnapshotDeduplicatesAndRestores(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. First snapshot writes a backup archive.
	arch1, created, err := Snapshot(dir)
	if err != nil || !created || arch1 == "" {
		t.Fatalf("first Snapshot: created=%v arch=%q err=%v", created, arch1, err)
	}

	// 2. Second snapshot with identical content is deduplicated (created=false).
	if _, created2, err := Snapshot(dir); err != nil || created2 {
		t.Fatalf("expected deduplicated no-op snapshot, got created=%v err=%v", created2, err)
	}

	// 3. Corrupt config.json and restore from arch1.
	if err := os.WriteFile(cfgPath, []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(dir, arch1); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil || string(got) != `{"version":1}` {
		t.Fatalf("after Restore got %q, %v", got, err)
	}
}

func TestSnapshotAndRestoreRoundTripCoreData(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	st := store.New(homeDir)
	project, workspace, err := st.CreateWorkspaceForDirectory(repoDir, "")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := st.SaveDaemonConfigChecked(map[string]any{
		"autoArchiveAfterMerge": true,
		"appendSystemPrompt":    "keep me",
	}); err != nil {
		t.Fatalf("save config: %v", err)
	}
	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, store.LabelDefinition{Name: "Urgent", Color: "red"}, true); err != nil {
		t.Fatalf("assign label: %v", err)
	}

	scheduleName := "nightly"
	schedules := schedule.NewService(homeDir, schedule.Hooks{})
	createdSchedule, err := schedules.Create(schedule.CreateInput{
		Name:    &scheduleName,
		Prompt:  "check the build",
		Cadence: schedule.Cadence{Type: "every", EveryMs: 60_000},
		Target:  schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{Provider: "mock", Cwd: repoDir}},
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}

	// A different JSON file at either level must not widen the core backup.
	for _, rel := range []string{"local.json", "projects/local.json"} {
		if err := os.WriteFile(filepath.Join(homeDir, rel), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	arch, created, err := Snapshot(homeDir)
	if err != nil || !created || arch == "" {
		t.Fatalf("first Snapshot: arch=%q created=%v err=%v", arch, created, err)
	}

	names := keysOf(readTestArchive(t, arch))
	slices.Sort(names)
	want := []string{"config.json", "projects/labels.json", "projects/projects.json", "projects/workspaces.json", "schedules/" + createdSchedule.ID + ".json"}
	if !slices.Equal(names, want) {
		t.Fatalf("snapshot entries = %v, want %v", names, want)
	}

	restoredHome := t.TempDir()
	if err := Restore(restoredHome, arch); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	restored := store.New(restoredHome)
	projects, err := restored.ListProjects()
	if err != nil {
		t.Fatalf("list restored projects: %v", err)
	}
	if len(projects) != 1 || projects[0].ProjectID != project.ProjectID || projects[0].RootPath != project.RootPath {
		t.Fatalf("restored projects = %+v, want project %s at %s", projects, project.ProjectID, project.RootPath)
	}
	workspaces, err := restored.ListWorkspaces()
	if err != nil {
		t.Fatalf("list restored workspaces: %v", err)
	}
	if len(workspaces) != 1 || workspaces[0].WorkspaceID != workspace.WorkspaceID || workspaces[0].Cwd != workspace.Cwd {
		t.Fatalf("restored workspaces = %+v, want workspace %s at %s", workspaces, workspace.WorkspaceID, workspace.Cwd)
	}
	labels, err := restored.ListLabels()
	if err != nil {
		t.Fatalf("list restored labels: %v", err)
	}
	if len(labels) != 1 || labels[0].Name != "Urgent" || labels[0].Color != "red" {
		t.Fatalf("restored labels = %+v, want Urgent/red", labels)
	}
	cfg := restored.LoadDaemonConfig()
	if cfg["autoArchiveAfterMerge"] != true || cfg["appendSystemPrompt"] != "keep me" {
		t.Fatalf("restored config = %+v", cfg)
	}
	restoredSchedules, err := schedule.NewService(restoredHome, schedule.Hooks{}).List()
	if err != nil {
		t.Fatalf("list restored schedules: %v", err)
	}
	if len(restoredSchedules) != 1 || restoredSchedules[0].ID != createdSchedule.ID || restoredSchedules[0].Prompt != "check the build" {
		t.Fatalf("restored schedules = %+v, want schedule %s", restoredSchedules, createdSchedule.ID)
	}
}

func TestScheduleChangeTriggersSnapshotAndUnrelatedFilesAreIgnored(t *testing.T) {
	homeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(homeDir, "config.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repoDir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scheduleName := "nightly"
	svc := schedule.NewService(homeDir, schedule.Hooks{})
	created, err := svc.Create(schedule.CreateInput{
		Name:    &scheduleName,
		Prompt:  "check the build",
		Cadence: schedule.Cadence{Type: "every", EveryMs: 60_000},
		Target:  schedule.Target{Type: "new-agent", Config: &schedule.TargetConfig{Provider: "mock", Cwd: repoDir}},
	})
	if err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	arch1, created1, err := Snapshot(homeDir)
	if err != nil || !created1 || arch1 == "" {
		t.Fatalf("first Snapshot: arch=%q created=%v err=%v", arch1, created1, err)
	}
	if _, created2, err := Snapshot(homeDir); err != nil || created2 {
		t.Fatalf("unchanged Snapshot: created=%v err=%v", created2, err)
	}

	unrelated := map[string]string{
		"daemon.log":              "log",
		"projects.json":           "[]",
		"projects/icons/icon.bin": "icon",
		"schedules/notes.txt":     "notes",
	}
	for rel, body := range unrelated {
		full := filepath.Join(homeDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, created3, err := Snapshot(homeDir); err != nil || created3 {
		t.Fatalf("Snapshot after unrelated files changed: created=%v err=%v", created3, err)
	}

	newPrompt := "check the deploy"
	if _, err := svc.Update(schedule.UpdateInput{ID: created.ID, Prompt: &newPrompt}); err != nil {
		t.Fatalf("update schedule: %v", err)
	}
	arch2, created4, err := Snapshot(homeDir)
	if err != nil || !created4 || arch2 == "" || arch2 == arch1 {
		t.Fatalf("Snapshot after schedule change: arch=%q first=%q created=%v err=%v", arch2, arch1, created4, err)
	}

	entries := readTestArchive(t, arch2)
	if _, ok := entries["schedules/"+created.ID+".json"]; !ok {
		t.Fatalf("archive missing schedule file, entries=%v", keysOf(entries))
	}
	for rel := range unrelated {
		if _, ok := entries[rel]; ok {
			t.Fatalf("archive backed up unrelated file %s", rel)
		}
	}

	if err := os.RemoveAll(filepath.Join(homeDir, "schedules")); err != nil {
		t.Fatal(err)
	}
	if err := Restore(homeDir, arch2); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	restored, err := schedule.NewService(homeDir, schedule.Hooks{}).List()
	if err != nil {
		t.Fatalf("list restored schedules: %v", err)
	}
	if len(restored) != 1 || restored[0].ID != created.ID || restored[0].Prompt != newPrompt {
		t.Fatalf("restored schedules = %+v, want prompt %q", restored, newPrompt)
	}
}

func TestRestoreWritesOnlyAllowedCorePaths(t *testing.T) {
	root := t.TempDir()
	homeDir := filepath.Join(root, "home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := writeTestTarGz(t, []testTarEntry{
		{name: "config.json", body: `{"version":1}`},
		{name: "projects/projects.json", body: "projects"},
		{name: "projects/workspaces.json", body: "workspaces"},
		{name: "projects/labels.json", body: "labels"},
		{name: "schedules/abc123.json", body: "schedule"},
		{name: "notes.txt", body: "overwrite"},
		{name: "daemon.log", body: "log"},
		{name: "projects/icons/icon.bin", body: "icon"},
		{name: "schedules/notes.txt", body: "notes"},
		{name: "../escaped.txt", body: "escape"},
		{name: "projects/../../escaped2.txt", body: "escape2"},
		{name: "/absolute.txt", body: "absolute"},
		{name: "schedules/link.json", typeflag: tar.TypeSymlink, linkname: "../escaped.txt"},
		{name: "projects", typeflag: tar.TypeDir},
	})
	if err := Restore(homeDir, archive); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	want := map[string]string{
		"config.json":              `{"version":1}`,
		"projects/projects.json":   "projects",
		"projects/workspaces.json": "workspaces",
		"projects/labels.json":     "labels",
		"schedules/abc123.json":    "schedule",
	}
	for rel, body := range want {
		got, err := os.ReadFile(filepath.Join(homeDir, filepath.FromSlash(rel)))
		if err != nil || string(got) != body {
			t.Fatalf("restored %s = %q, %v; want %q", rel, got, err, body)
		}
	}
	for _, rel := range []string{"daemon.log", "projects/icons/icon.bin", "schedules/notes.txt", "projects.json", "workspaces.json", "labels.json", "absolute.txt"} {
		if _, err := os.Lstat(filepath.Join(homeDir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("Restore wrote disallowed path %s (err=%v)", rel, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(homeDir, "schedules", "link.json")); !os.IsNotExist(err) {
		t.Fatalf("Restore created symlink entry: %v", err)
	}
	for _, escaped := range []string{filepath.Join(root, "escaped.txt"), filepath.Join(root, "escaped2.txt")} {
		if _, err := os.Lstat(escaped); !os.IsNotExist(err) {
			t.Fatalf("Restore escaped home dir to %s: %v", escaped, err)
		}
	}
	gotNotes, err := os.ReadFile(filepath.Join(homeDir, "notes.txt"))
	if err != nil || string(gotNotes) != "keep me" {
		t.Fatalf("unrelated file was changed: %q, %v", gotNotes, err)
	}
}

func TestSnapshotSkipsSymlinksAndUnrelatedFiles(t *testing.T) {
	root := t.TempDir()
	secretDir := filepath.Join(root, "secret")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "secret.json")
	if err := os.WriteFile(secretFile, []byte(`{"secret":"do-not-backup"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(root, "home")
	for _, dir := range []string{"projects", "schedules"} {
		if err := os.MkdirAll(filepath.Join(homeDir, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"config.json":            `{"version":1}`,
		"projects/projects.json": `[{"projectId":"prj_1"}]`,
		"schedules/abc.json":     `{"id":"abc"}`,
		"daemon.log":             "unrelated",
		"schedules/notes.txt":    "unrelated",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(homeDir, filepath.FromSlash(rel)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(secretFile, filepath.Join(homeDir, "schedules", "evil.json")); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(homeDir, "projects", "workspaces.json")); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}

	arch, created, err := Snapshot(homeDir)
	if err != nil || !created || arch == "" {
		t.Fatalf("Snapshot: arch=%q created=%v err=%v", arch, created, err)
	}
	entries := readTestArchive(t, arch)
	wantNames := []string{"config.json", "projects/projects.json", "schedules/abc.json"}
	if len(entries) != len(wantNames) {
		t.Fatalf("archive entries = %v, want %v", keysOf(entries), wantNames)
	}
	for _, name := range wantNames {
		if _, ok := entries[name]; !ok {
			t.Fatalf("archive missing %s, entries=%v", name, keysOf(entries))
		}
	}
	for name, body := range entries {
		if body == `{"secret":"do-not-backup"}` {
			t.Fatalf("archive followed a symlink into %s", name)
		}
	}

	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(filepath.Join(outsideDir, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "projects", "projects.json"), []byte(`[{"projectId":"outside"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkHome := filepath.Join(root, "symlink-home")
	if err := os.MkdirAll(symlinkHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "projects"), filepath.Join(symlinkHome, "projects")); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}
	if arch, created, err := Snapshot(symlinkHome); err != nil || created || arch != "" {
		t.Fatalf("Snapshot followed a symlinked directory: arch=%q created=%v err=%v", arch, created, err)
	}
}

func TestRestoreRefusesToWriteThroughSymlink(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(root, "home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(homeDir, "projects")); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}
	archive := writeTestTarGz(t, []testTarEntry{{name: "projects/projects.json", body: "[]"}})
	if err := Restore(homeDir, archive); err == nil {
		t.Fatal("Restore wrote through a symlinked parent directory")
	}
	if _, err := os.Stat(filepath.Join(outside, "projects.json")); !os.IsNotExist(err) {
		t.Fatalf("Restore wrote outside the home dir: %v", err)
	}
}

func TestRestoreReplacesFileSymlinkWithoutModifyingTarget(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.json")
	if err := os.WriteFile(secret, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(root, "home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(homeDir, "config.json")); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}
	archive := writeTestTarGz(t, []testTarEntry{{name: "config.json", body: `{"version":1}`}})
	if err := Restore(homeDir, archive); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	gotSecret, err := os.ReadFile(secret)
	if err != nil || string(gotSecret) != "untouched" {
		t.Fatalf("Restore followed the symlink: %q, %v", gotSecret, err)
	}
	info, err := os.Lstat(filepath.Join(homeDir, "config.json"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("config.json was not replaced with a regular file: %v, %v", info, err)
	}
	got, err := os.ReadFile(filepath.Join(homeDir, "config.json"))
	if err != nil || string(got) != `{"version":1}` {
		t.Fatalf("restored config.json = %q, %v", got, err)
	}
}

type testTarEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
}

func writeTestTarGz(t *testing.T, entries []testTarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typeflag := e.typeflag
		if typeflag == 0 {
			typeflag = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: typeflag,
			Mode:     0o600,
			Linkname: e.linkname,
		}
		if typeflag == tar.TypeReg || typeflag == tar.TypeRegA {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Size > 0 {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "test-backup.tar.gz")
	if err := os.WriteFile(archivePath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return archivePath
}

func readTestArchive(t *testing.T, archivePath string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	out := map[string]string{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = string(data)
	}
	return out
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSnapshotRefusesUnfinishedLabelCommit(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "projects"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"workspaces.json", "labels-commit.json"} {
		if err := os.WriteFile(filepath.Join(dir, "projects", name), []byte("[]"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, created, err := Snapshot(dir); err == nil || created {
		t.Fatalf("backup accepted partial commit: created=%v err=%v", created, err)
	}
}
