package store

import (
	"os"
	"path/filepath"
	"testing"
)

func mustLoadLabelCatalog(t *testing.T, st *Store) LabelCatalog {
	t.Helper()
	catalog, err := st.LoadLabelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestLabelCatalogWriteFailurePreservesAssignments(t *testing.T) {
	st, ids := newLabelStore(t, 1)
	assign(t, st, ids[0], "A", "red", true)
	before := mustLoadLabelCatalog(t, st)
	writer := st.writeLabelFile
	st.writeLabelFile = func(path string, data []byte, mode os.FileMode) error {
		if filepath.Base(path) == "labels.json" {
			return os.ErrPermission
		}
		return writer(path, data, mode)
	}
	if _, err := st.SetWorkspaceLabelAssignment(ids[0], LabelDefinition{Name: "B", Color: "sky"}, true); err == nil {
		t.Error("acknowledged failed create")
	}
	name := "Renamed"
	if _, err := st.UpdateLabel("A", &name, nil); err == nil {
		t.Error("acknowledged failed rename")
	}
	if _, err := st.DeleteLabel("A"); err == nil {
		t.Error("acknowledged failed delete")
	}
	if labels, err := st.ListWorkspaces(); err != nil || len(labels) != 1 || len(labels[0].Labels) != 1 || labels[0].Labels[0] != "A" {
		t.Fatalf("assignments changed: %+v, %v", labels, err)
	}
	if after := mustLoadLabelCatalog(t, st); after.HeadSeq != before.HeadSeq || len(after.Labels) != 1 || after.Labels[0].Name != "A" {
		t.Fatalf("catalog changed: %+v", after)
	}
	st.writeLabelFile = writer
	if _, err := st.UpdateLabel("A", &name, nil); err != nil {
		t.Fatal(err)
	}
	if after := mustLoadLabelCatalog(t, st); after.HeadSeq != before.HeadSeq+1 || after.Labels[0].Name != name {
		t.Fatalf("retry: %+v", after)
	}
}

func TestLabelRollbackFailureAllowsRetryAfterRepair(t *testing.T) {
	st, ids := newLabelStore(t, 1)
	writer := st.writeLabelFile
	st.writeLabelFile = func(string, []byte, os.FileMode) error { return os.ErrPermission }
	_, err := st.SetWorkspaceLabelAssignment(ids[0], LabelDefinition{Name: "B", Color: "sky"}, true)
	if labelErrorCode(err) != "workspace_label_storage_uncertain" {
		t.Fatalf("rollback failure: %v", err)
	}
	if _, err := st.DeleteLabel("B"); labelErrorCode(err) != "workspace_label_storage_uncertain" {
		t.Fatalf("mutation after failed rollback: %v", err)
	}
	st.writeLabelFile = writer
	if _, err := st.SetWorkspaceLabelAssignment(ids[0], LabelDefinition{Name: "C", Color: "red"}, true); err != nil {
		t.Fatal(err)
	}
	if labels := labelsOf(t, st, ids[0]); len(labels) != 1 || labels[0] != "C" {
		t.Fatalf("retry kept rejected assignments: %v", labels)
	}
}

func TestLabelRetryPreservesInterveningWorkspaceEdits(t *testing.T) {
	st, ids := newLabelStore(t, 1)
	writer := st.writeLabelFile
	st.writeLabelFile = func(string, []byte, os.FileMode) error { return os.ErrPermission }
	if _, err := st.SetWorkspaceLabelAssignment(ids[0], LabelDefinition{Name: "B", Color: "sky"}, true); err == nil {
		t.Fatal("expected double failure")
	}
	st.writeLabelFile = writer
	if _, _, err := st.CreateWorkspaceForDirectory(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadLabelCatalog(); labelErrorCode(err) != "workspace_label_storage_uncertain" {
		t.Fatalf("read after conflicting write: %v", err)
	}
	if workspaces, err := st.ListWorkspaces(); err != nil || len(workspaces) != 2 {
		t.Fatalf("lost workspace: %v (%v)", workspaces, err)
	}
}

func TestLabelCatalogRejectsDamage(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	_, ws, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "projects", "labels.json")
	for _, damaged := range []string{"{", "null", `{"generation":"g","labels":[]}`, `{"generation":"g","headSeq":-1,"labels":[]}`, `{"generation":"g","headSeq":24,"labels":null}`, `{"generation":"g","headSeq":24,"labels":[{"name":"A","color":"invalid"}]}`} {
		if err := os.WriteFile(path, []byte(damaged), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListLabels(); labelErrorCode(err) != "workspace_label_storage_uncertain" {
			t.Errorf("list on %q: %v", damaged, err)
		}
		if _, err := st.InspectLabelUsage("New"); labelErrorCode(err) != "workspace_label_storage_uncertain" {
			t.Errorf("inspect on %q: %v", damaged, err)
		}
		if _, err := st.SetWorkspaceLabelAssignment(ws.WorkspaceID, LabelDefinition{Name: "New", Color: "red"}, true); labelErrorCode(err) != "workspace_label_storage_uncertain" {
			t.Errorf("assign on %q: %v", damaged, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != damaged {
			t.Fatalf("invalid catalog overwritten: %s (%v)", got, err)
		}
	}
}

// The catalog file doubles as the older bare-array labels file, so every writer has to keep the
// catalog shape. Writing an array there made the next read see no labels at all, and the rewrite
// that followed dropped everything the array had not carried.
func TestSetWorkspaceLabelAssignmentKeepsEveryLabel(t *testing.T) {
	st := New(t.TempDir())
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Urgent", Color: "red"}, true); err != nil {
		t.Fatalf("assign urgent: %v", err)
	}
	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Frontend", Color: "sky"}, true); err != nil {
		t.Fatalf("assign frontend: %v", err)
	}

	catalog := mustLoadLabelCatalog(t, st)
	names := map[string]string{}
	for _, label := range catalog.Labels {
		names[label.Name] = label.Color
	}
	if names["Urgent"] != "red" {
		t.Fatalf("expected Urgent to survive, got %v", catalog.Labels)
	}
	if names["Frontend"] != "sky" {
		t.Fatalf("expected Frontend in the catalog, got %v", catalog.Labels)
	}
}

func TestUpdateLabelKeepsTheOtherLabels(t *testing.T) {
	st := New(t.TempDir())
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Urgent", Color: "red"}, true); err != nil {
		t.Fatalf("assign urgent: %v", err)
	}
	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Frontend", Color: "sky"}, true); err != nil {
		t.Fatalf("assign frontend: %v", err)
	}

	blocked, amber := "Blocked", "amber"
	if _, err := st.UpdateLabel("Urgent", &blocked, &amber); err != nil {
		t.Fatalf("update label: %v", err)
	}

	catalog := mustLoadLabelCatalog(t, st)
	names := map[string]string{}
	for _, label := range catalog.Labels {
		names[label.Name] = label.Color
	}
	if names["Blocked"] != "amber" {
		t.Fatalf("expected the rename to land, got %v", catalog.Labels)
	}
	if names["Frontend"] != "sky" {
		t.Fatalf("expected Frontend to survive the rename, got %v", catalog.Labels)
	}
}

func TestLabelCatalogGenerationSurvivesAnAssignment(t *testing.T) {
	st := New(t.TempDir())
	_, workspace, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	before := mustLoadLabelCatalog(t, st)
	if _, err := st.SetWorkspaceLabelAssignment(workspace.WorkspaceID, LabelDefinition{Name: "Urgent", Color: "red"}, true); err != nil {
		t.Fatalf("assign urgent: %v", err)
	}
	after := mustLoadLabelCatalog(t, st)
	if after.Generation != before.Generation {
		t.Fatalf("assignment changed the generation: %q -> %q", before.Generation, after.Generation)
	}
	if after.HeadSeq != before.HeadSeq+1 {
		t.Fatalf("assignment did not commit its revision: %d -> %d", before.HeadSeq, after.HeadSeq)
	}
}
