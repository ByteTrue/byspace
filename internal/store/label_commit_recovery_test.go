package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/home"
)

func preparedLabelRecoveryHome(t *testing.T) (string, string, string) {
	t.Helper()
	homeDir := t.TempDir()
	st := New(homeDir)
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	assign(t, st, workspace.WorkspaceID, "Urgent", "red", true)
	catalog := mustLoadLabelCatalog(t, st)
	return homeDir, workspace.WorkspaceID, catalog.Generation
}

func crashLabelCommitBetweenWrites(t *testing.T, homeDir, workspaceID, name, color string) LabelCatalog {
	t.Helper()
	st := New(homeDir)
	writer := st.writeLabelFile
	st.writeLabelFile = func(path string, data []byte, mode os.FileMode) error {
		if filepath.Base(path) == "labels.json" {
			panic("simulated process exit before catalog write")
		}
		return writer(path, data, mode)
	}
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected the simulated process exit")
			}
		}()
		_, _ = st.SetWorkspaceLabelAssignment(workspaceID, LabelDefinition{Name: name, Color: color}, true)
	}()
	return mustLoadCatalogBytes(t, filepath.Join(homeDir, home.LabelCatalogFile))
}

func mustLoadCatalogBytes(t *testing.T, path string) LabelCatalog {
	t.Helper()
	var catalog LabelCatalog
	if err := home.ReadJSONFile(path, &catalog); err != nil {
		t.Fatal(err)
	}
	return catalog
}

func rawFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func crashJournalBytes(t *testing.T, homeDir, workspaceID string) []byte {
	t.Helper()
	st := New(homeDir)
	writer := st.writeLabelFile
	st.writeLabelFile = func(path string, data []byte, mode os.FileMode) error {
		if filepath.Base(path) == "labels.json" {
			panic("simulated process exit before catalog write")
		}
		return writer(path, data, mode)
	}
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected the simulated process exit")
			}
		}()
		_, _ = st.SetWorkspaceLabelAssignment(workspaceID, LabelDefinition{Name: "Frontend", Color: "sky"}, true)
	}()
	return rawFileBytes(t, filepath.Join(homeDir, home.LabelCommitFile))
}

func TestLabelCommitRecoveryFailurePreservesOriginalFiles(t *testing.T) {
	tests := []struct {
		name   string
		damage func(t *testing.T, homeDir, workspaceID string) []byte
	}{
		{
			name: "malformed JSON",
			damage: func(t *testing.T, _, _ string) []byte {
				return []byte("{")
			},
		},
		{
			name: "missing target fields",
			damage: func(t *testing.T, _, _ string) []byte {
				return []byte(`{"version":1,"generation":"gen_1","seq":2,"catalog":{"generation":"gen_1","headSeq":2,"labels":[]},"workspaces":[]}`)
			},
		},
		{
			name: "digest mismatch",
			damage: func(t *testing.T, homeDir, workspaceID string) []byte {
				raw := crashJournalBytes(t, homeDir, workspaceID)
				var journal labelCommitJournal
				if err := json.Unmarshal(raw, &journal); err != nil {
					t.Fatal(err)
				}
				journal.Catalog.Labels[0].Color = "amber"
				tampered, err := home.EncodeJSON(journal)
				if err != nil {
					t.Fatal(err)
				}
				return tampered
			},
		},
		{
			name: "invalid catalog definition",
			damage: func(t *testing.T, homeDir, workspaceID string) []byte {
				raw := crashJournalBytes(t, homeDir, workspaceID)
				var journal labelCommitJournal
				if err := json.Unmarshal(raw, &journal); err != nil {
					t.Fatal(err)
				}
				journal.Catalog.Labels = append(journal.Catalog.Labels, LabelDefinition{Name: "Urgent", Color: "red"})
				tampered, err := home.EncodeJSON(journal)
				if err != nil {
					t.Fatal(err)
				}
				return tampered
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			freshHome := t.TempDir()
			freshStore := New(freshHome)
			_, ws, err := freshStore.CreateWorkspaceForDirectory(t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			assign(t, freshStore, ws.WorkspaceID, "Urgent", "red", true)
			journalPath := filepath.Join(freshHome, home.LabelCommitFile)
			journalBytes := tc.damage(t, freshHome, ws.WorkspaceID)
			if err := os.WriteFile(journalPath, journalBytes, 0o600); err != nil {
				t.Fatal(err)
			}
			labelsPath := filepath.Join(freshHome, home.LabelCatalogFile)
			workspacesPath := filepath.Join(freshHome, home.WorkspacesFile)
			labelsBefore := rawFileBytes(t, labelsPath)
			workspacesBefore := rawFileBytes(t, workspacesPath)

			reopened := New(freshHome)
			if _, err := reopened.LoadLabelCatalog(); labelErrorCode(err) != "workspace_label_storage_uncertain" {
				t.Fatalf("load catalog error = %v", err)
			}
			if _, err := reopened.ListLabels(); labelErrorCode(err) != "workspace_label_storage_uncertain" {
				t.Fatalf("list labels error = %v", err)
			}
			if _, err := reopened.ListWorkspaces(); labelErrorCode(err) != "workspace_label_storage_uncertain" {
				t.Fatalf("list workspaces error = %v", err)
			}
			if err := reopened.RecoverLabelCommit(); err == nil {
				t.Fatal("RecoverLabelCommit reported success for damaged journal")
			}
			if got := rawFileBytes(t, labelsPath); string(got) != string(labelsBefore) {
				t.Fatalf("failed recovery rewrote labels catalog:\nbefore=%s\nafter=%s", labelsBefore, got)
			}
			if got := rawFileBytes(t, workspacesPath); string(got) != string(workspacesBefore) {
				t.Fatalf("failed recovery rewrote workspaces:\nbefore=%s\nafter=%s", workspacesBefore, got)
			}
			if got := rawFileBytes(t, journalPath); string(got) != string(journalBytes) {
				t.Fatalf("failed recovery did not preserve journal evidence")
			}

			// Removing the damaged evidence lets the operator continue from the original files.
			if err := os.Remove(journalPath); err != nil {
				t.Fatal(err)
			}
			if err := reopened.RecoverLabelCommit(); err != nil {
				t.Fatalf("recover after removing damaged journal: %v", err)
			}
			if _, err := reopened.ListWorkspaces(); err != nil {
				t.Fatalf("list workspaces after repair: %v", err)
			}
			if _, err := reopened.LoadLabelCatalog(); err != nil {
				t.Fatalf("load catalog after repair: %v", err)
			}
			if got := rawFileBytes(t, labelsPath); string(got) != string(labelsBefore) {
				t.Fatalf("repair rewrote labels catalog")
			}
			if got := rawFileBytes(t, workspacesPath); string(got) != string(workspacesBefore) {
				t.Fatalf("repair rewrote workspaces")
			}
		})
	}
}

func TestLabelCommitRecoveryRefusesInterveningWorkspaceEdit(t *testing.T) {
	homeDir, workspaceID, _ := preparedLabelRecoveryHome(t)
	crashLabelCommitBetweenWrites(t, homeDir, workspaceID, "Frontend", "sky")
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	journalBefore := rawFileBytes(t, journalPath)
	labelsPath := filepath.Join(homeDir, home.LabelCatalogFile)
	labelsBefore := rawFileBytes(t, labelsPath)

	workspacesPath := filepath.Join(homeDir, home.WorkspacesFile)
	workspaces, err := readJSONArray[WorkspaceRecord](workspacesPath)
	if err != nil {
		t.Fatal(err)
	}
	extra := workspaces[0]
	extra.WorkspaceID = "wks_intervening"
	workspaces = append(workspaces, extra)
	intervening, err := home.EncodeJSON(workspaces)
	if err != nil {
		t.Fatal(err)
	}
	if err := home.WriteAtomic(workspacesPath, intervening, 0o600); err != nil {
		t.Fatal(err)
	}

	reopened := New(homeDir)
	if err := reopened.RecoverLabelCommit(); err == nil {
		t.Fatal("recovery overwrote an intervening workspace edit")
	}
	if got := rawFileBytes(t, labelsPath); string(got) != string(labelsBefore) {
		t.Fatalf("failed recovery rewrote labels catalog")
	}
	if got := rawFileBytes(t, workspacesPath); string(got) != string(intervening) {
		t.Fatalf("failed recovery rewrote workspace edits:\nwant=%s\ngot=%s", intervening, got)
	}
	if got := rawFileBytes(t, journalPath); string(got) != string(journalBefore) {
		t.Fatalf("failed recovery did not preserve journal evidence")
	}
	if _, err := reopened.ListWorkspaces(); labelErrorCode(err) != "workspace_label_storage_uncertain" {
		t.Fatalf("list workspaces after refused recovery = %v", err)
	}
}

func TestLabelCommitRecoveryWriteFailureRestoresOriginalFiles(t *testing.T) {
	homeDir := t.TempDir()
	st := New(homeDir)
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	assign(t, st, workspace.WorkspaceID, "Urgent", "red", true)

	st.core.writeFile = func(path string, data []byte, perm os.FileMode) error {
		if filepath.Base(path) == "workspaces.json" {
			panic("simulated process exit before workspace write")
		}
		return home.WriteAtomic(path, data, perm)
	}
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected the simulated process exit")
			}
		}()
		_, _ = st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Frontend", Color: "sky"}, true)
	}()

	labelsPath := filepath.Join(homeDir, home.LabelCatalogFile)
	workspacesPath := filepath.Join(homeDir, home.WorkspacesFile)
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	labelsBefore := rawFileBytes(t, labelsPath)
	workspacesBefore := rawFileBytes(t, workspacesPath)
	journalBefore := rawFileBytes(t, journalPath)

	reopened := New(homeDir)

	// Fail recovery at the catalog write before any file is replaced.
	reopened.writeLabelFile = func(path string, data []byte, mode os.FileMode) error {
		if filepath.Base(path) == "labels.json" {
			return os.ErrPermission
		}
		return home.WriteAtomic(path, data, mode)
	}
	if err := reopened.RecoverLabelCommit(); err == nil {
		t.Fatal("recovery reported success while catalog write failed")
	}
	if got := rawFileBytes(t, labelsPath); string(got) != string(labelsBefore) {
		t.Fatalf("failed catalog recovery changed labels")
	}
	if got := rawFileBytes(t, workspacesPath); string(got) != string(workspacesBefore) {
		t.Fatalf("failed catalog recovery changed workspaces")
	}
	if got := rawFileBytes(t, journalPath); string(got) != string(journalBefore) {
		t.Fatalf("failed catalog recovery removed journal")
	}

	// Fail recovery at the workspace write after the catalog write succeeds; the catalog must be
	// restored and the journal kept for a later retry.
	reopened.writeLabelFile = home.WriteAtomic
	reopened.core.writeFile = func(path string, data []byte, perm os.FileMode) error {
		if filepath.Base(path) == "workspaces.json" {
			return errors.New("workspace write failed")
		}
		return home.WriteAtomic(path, data, perm)
	}
	if err := reopened.RecoverLabelCommit(); err == nil {
		t.Fatal("recovery reported success while workspace write failed")
	}
	if got := rawFileBytes(t, labelsPath); string(got) != string(labelsBefore) {
		t.Fatalf("failed workspace recovery did not restore labels:\nwant=%s\ngot=%s", labelsBefore, got)
	}
	if got := rawFileBytes(t, workspacesPath); string(got) != string(workspacesBefore) {
		t.Fatalf("failed workspace recovery changed workspaces")
	}
	if got := rawFileBytes(t, journalPath); string(got) != string(journalBefore) {
		t.Fatalf("failed workspace recovery removed journal")
	}

	reopened.core.writeFile = nil
	if err := reopened.RecoverLabelCommit(); err != nil {
		t.Fatalf("recovery retry failed: %v", err)
	}
	recoveredCatalog, err := reopened.LoadLabelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if recoveredCatalog.HeadSeq != 2 || len(recoveredCatalog.Labels) != 2 {
		t.Fatalf("recovered catalog = %+v", recoveredCatalog)
	}
	workspaces, err := reopened.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || !slices.Equal(workspaces[0].Labels, []string{"Urgent", "Frontend"}) {
		t.Fatalf("recovered workspaces = %+v", workspaces)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("successful recovery left journal: %v", err)
	}
}

func TestLabelCommitRecoversDirectlyFromJournalOnlyState(t *testing.T) {
	homeDir := t.TempDir()
	st := New(homeDir)
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	assign(t, st, workspace.WorkspaceID, "Urgent", "red", true)
	before := mustLoadLabelCatalog(t, st)
	writer := st.core.writeFile
	st.core.writeFile = func(path string, data []byte, perm os.FileMode) error {
		if filepath.Base(path) == "workspaces.json" {
			panic("simulated process exit before workspace write")
		}
		if writer != nil {
			return writer(path, data, perm)
		}
		return home.WriteAtomic(path, data, perm)
	}
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("expected simulated process exit")
			}
		}()
		_, _ = st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Frontend", Color: "sky"}, true)
	}()
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	if _, err := os.Stat(journalPath); err != nil {
		t.Fatalf("journal missing after simulated exit: %v", err)
	}

	reopened := New(homeDir)
	catalog, err := reopened.LoadLabelCatalog()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	if catalog.HeadSeq != before.HeadSeq+1 || len(catalog.Labels) != 2 {
		t.Fatalf("recovered catalog = %+v", catalog)
	}
	workspaces, err := reopened.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || !slices.Equal(workspaces[0].Labels, []string{"Urgent", "Frontend"}) {
		t.Fatalf("recovered workspaces = %+v", workspaces)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("recovery left journal behind: %v", err)
	}
}

func TestLabelCommitRecoveryRemovesJournalWhenBothFilesAlreadyCommitted(t *testing.T) {
	homeDir, workspaceID, _ := preparedLabelRecoveryHome(t)
	crashLabelCommitBetweenWrites(t, homeDir, workspaceID, "Frontend", "sky")
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	var journal labelCommitJournal
	if err := home.ReadJSONFile(journalPath, &journal); err != nil {
		t.Fatal(err)
	}
	targetCatalog, err := home.EncodeJSON(journal.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	labelsPath := filepath.Join(homeDir, home.LabelCatalogFile)
	if err := home.WriteAtomic(labelsPath, targetCatalog, 0o600); err != nil {
		t.Fatal(err)
	}
	// Both files now already match the after-image; startup recovery only clears the journal.
	reopened := New(homeDir)
	catalog, err := reopened.LoadLabelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if catalog.HeadSeq != 2 || len(catalog.Labels) != 2 {
		t.Fatalf("catalog after completed recovery = %+v", catalog)
	}
	workspaces, err := reopened.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || !slices.Equal(workspaces[0].Labels, []string{"Urgent", "Frontend"}) {
		t.Fatalf("workspaces after completed recovery = %+v", workspaces)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("recovery left journal behind: %v", err)
	}
}

func TestInterruptedLabelRenameAndDeleteRecoverReferences(t *testing.T) {
	tests := []struct {
		name  string
		run   func(t *testing.T, st *Store, workspaceID string)
		check func(t *testing.T, catalog LabelCatalog, labels []string)
	}{
		{
			name: "rename",
			run: func(t *testing.T, st *Store, workspaceID string) {
				blocked := "Blocked"
				if _, err := st.UpdateLabel("Urgent", &blocked, nil); err == nil {
					t.Fatal("rename succeeded despite simulated exit")
				}
			},
			check: func(t *testing.T, catalog LabelCatalog, labels []string) {
				if len(catalog.Labels) != 2 || catalog.Labels[0] != (LabelDefinition{Name: "Blocked", Color: "red"}) || catalog.Labels[1].Name != "Frontend" {
					t.Fatalf("catalog after rename recovery = %+v", catalog.Labels)
				}
				if !slices.Equal(labels, []string{"Blocked", "Frontend"}) {
					t.Fatalf("workspace labels after rename recovery = %v", labels)
				}
			},
		},
		{
			name: "delete",
			run: func(t *testing.T, st *Store, workspaceID string) {
				if _, err := st.DeleteLabel("Frontend"); err == nil {
					t.Fatal("delete succeeded despite simulated exit")
				}
			},
			check: func(t *testing.T, catalog LabelCatalog, labels []string) {
				if len(catalog.Labels) != 1 || catalog.Labels[0].Name != "Urgent" {
					t.Fatalf("catalog after delete recovery = %+v", catalog.Labels)
				}
				if !slices.Equal(labels, []string{"Urgent"}) {
					t.Fatalf("workspace labels after delete recovery = %v", labels)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			homeDir := t.TempDir()
			st := New(homeDir)
			_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			assign(t, st, workspace.WorkspaceID, "Urgent", "red", true)
			assign(t, st, workspace.WorkspaceID, "Frontend", "sky", true)
			before := mustLoadLabelCatalog(t, st)
			writer := st.writeLabelFile
			st.writeLabelFile = func(path string, data []byte, mode os.FileMode) error {
				if filepath.Base(path) == "labels.json" {
					panic("simulated process exit before catalog write")
				}
				return writer(path, data, mode)
			}
			func() {
				defer func() {
					if recovered := recover(); recovered == nil {
						t.Fatal("expected simulated process exit")
					}
				}()
				tc.run(t, st, workspace.WorkspaceID)
			}()
			reopened := New(homeDir)
			catalog, err := reopened.LoadLabelCatalog()
			if err != nil {
				t.Fatal(err)
			}
			if catalog.HeadSeq != before.HeadSeq+1 || catalog.Generation != before.Generation {
				t.Fatalf("recovered revision = %+v, want seq %d", catalog, before.HeadSeq+1)
			}
			workspaces, err := reopened.ListWorkspaces()
			if err != nil {
				t.Fatal(err)
			}
			if len(workspaces) != 1 {
				t.Fatalf("recovered workspaces = %+v", workspaces)
			}
			tc.check(t, catalog, workspaces[0].Labels)
		})
	}
}

func TestLabelCommitWithoutCrashLeavesNoJournal(t *testing.T) {
	homeDir := t.TempDir()
	st := New(homeDir)
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	assign(t, st, workspace.WorkspaceID, "Urgent", "red", true)
	journalPath := filepath.Join(homeDir, home.LabelCommitFile)
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("cross-file commit left journal behind: %v", err)
	}
	// Single-file catalog transitions must not create a journal either.
	sky := "sky"
	if _, err := st.UpdateLabel("Urgent", nil, &sky); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(journalPath); !os.IsNotExist(err) {
		t.Fatalf("catalog-only commit left journal behind: %v", err)
	}
}

func TestReadConfigLeavesPendingLabelCommitToOwner(t *testing.T) {
	dir, id, _ := preparedLabelRecoveryHome(t)
	journal := crashJournalBytes(t, dir, id)
	path := filepath.Join(dir, home.LabelCatalogFile)
	before := rawFileBytes(t, path)
	New(dir).LoadDaemonConfig()
	if !slices.Equal(before, rawFileBytes(t, path)) || !slices.Equal(journal, rawFileBytes(t, filepath.Join(dir, home.LabelCommitFile))) {
		t.Fatal("configuration reader completed a pending label transaction")
	}
}
