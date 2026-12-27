package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A mutation that aborts must not persist the fields it already changed in memory.
func TestUpdateWorkspaceMutationFailureLeavesRecordUntouched(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	_, ws, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(home, "projects", "workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	canceled := errors.New("canceled")
	updated, err := st.UpdateWorkspace(ws.WorkspaceID, func(record *WorkspaceRecord) error {
		title := "half applied"
		record.Title = &title
		return canceled
	})
	if !errors.Is(err, canceled) || updated != nil {
		t.Fatalf("update = %+v, %v; want canceled update", updated, err)
	}
	after, err := os.ReadFile(filepath.Join(home, "projects", "workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("canceled update rewrote the record:\nbefore: %s\nafter: %s", before, after)
	}
}
