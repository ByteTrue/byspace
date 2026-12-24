package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestArchiveRejectsNewWorkspaceAndRollsBackAgentAndDetach(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	project := ProjectRecord{ProjectID: "project", RootPath: t.TempDir()}
	ws := WorkspaceRecord{WorkspaceID: "original", Cwd: project.RootPath, ProjectID: project.ProjectID}
	if err := s.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	root := AgentRecord{ID: "parent", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd, LastStatus: "running", RequiresAttention: true}
	child := AgentRecord{ID: "child", WorkspaceID: "external", Cwd: t.TempDir(), ParentAgentID: &root.ID,
		Labels: map[string]string{ParentAgentIDLabel: root.ID, OpenAgentTabLabelPrefix + "viewer": "true"}}
	for _, rec := range []AgentRecord{root, child} {
		if err := s.UpsertAgent(rec); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := s.PlanWorkspaceArchive([]WorkspaceRecord{ws}, &project)
	if err != nil || len(plan.Agents) != 1 || len(plan.Detached) != 1 {
		t.Fatalf("unexpected preparation: %+v %v", plan, err)
	}
	// Independently valid changes between native preparation and local commit
	// belong to the user, not to rollback's original planning snapshot.
	title := "renamed while archiving"
	root.Title = &title
	if err := s.UpsertAgent(root); err != nil {
		t.Fatal(err)
	}
	before, err := s.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	added := WorkspaceRecord{WorkspaceID: "new", Cwd: t.TempDir(), ProjectID: project.ProjectID}
	if err := s.UpsertWorkspace(added); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CommitArchive(plan, "2026-01-01T00:00:00Z"); !errors.Is(err, ErrArchiveChanged) {
		t.Fatalf("new workspace did not stop removal: %v", err)
	}
	if err := s.UpsertAgent(child); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ListAgents(); err != nil || !reflect.DeepEqual(got, before) {
		t.Fatalf("failed archive changed a record or committed a detach: %+v, %v", got, err)
	}
	if got, err := s.ListProjects(); err != nil || !reflect.DeepEqual(got, []ProjectRecord{project}) {
		t.Fatalf("project changed: %+v, %v", got, err)
	}
	if got, err := s.ListWorkspaces(); err != nil || !reflect.DeepEqual(got, []WorkspaceRecord{ws, added}) {
		t.Fatalf("workspaces changed: %+v, %v", got, err)
	}
}

func TestArchiveRejectsAReplacedHandoffJournal(t *testing.T) {
	s := New(t.TempDir())
	rec := AgentRecord{ID: "switched", Cwd: t.TempDir(), Provider: "target", ProviderHistory: &ProviderHistory{Context: "handoff", ContextPending: true}}
	if err := s.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	plan, err := s.PlanAgentArchive(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.ProviderHistory.ContextAttemptID = "new-attempt"
	if err := s.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CommitArchive(plan, "2026-01-01T00:00:00Z"); !errors.Is(err, ErrArchiveChanged) {
		t.Fatalf("archive crossed a handoff: %v", err)
	}
	saved, err := s.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt != nil || !reflect.DeepEqual(saved.ProviderHistory, rec.ProviderHistory) {
		t.Fatalf("lost the newer attempt: %+v, %v", saved, err)
	}
}

func TestArchiveKeepsNewerTimelineFromSameProviderSegment(t *testing.T) {
	s := New(t.TempDir())
	rec := AgentRecord{ID: "switched", Cwd: t.TempDir(), Provider: "target", ProviderHistory: &ProviderHistory{Context: "handoff"}}
	if err := s.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	plan, err := s.PlanAgentArchive(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	rec.ProviderHistory.Snapshot = []sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "assistant_message", Text: "last answer"}}}
	if err := s.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	const stamp = "2026-01-01T00:00:00Z"
	if _, err := s.CommitArchive(plan, stamp); err != nil {
		t.Fatal(err)
	}
	saved, err := s.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != stamp || !reflect.DeepEqual(saved.ProviderHistory, rec.ProviderHistory) {
		t.Fatalf("lost the latest timeline: %+v, %v", saved, err)
	}
}

func TestArchiveCannotInterpretAnUnreadableChildAsMissing(t *testing.T) {
	home := t.TempDir()
	s := New(home)
	rec := AgentRecord{ID: "root", Cwd: t.TempDir()}
	if err := s.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	plan, err := s.PlanAgentArchive(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "agents", ProjectDirNameFromCwd(rec.Cwd), "child.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CommitArchive(plan, "2026-01-01T00:00:00Z"); err == nil {
		t.Fatal("commit ignored unreadable record")
	}
	if _, err := s.PlanAgentArchive(rec.ID); err == nil {
		t.Fatal("preparation ignored unreadable record")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
		t.Fatalf("unreadable record overwritten: %q %v", data, err)
	}
	if saved, err := s.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt != nil {
		t.Fatalf("root was archived: %+v %v", saved, err)
	}
}
