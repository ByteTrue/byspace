package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mustAgent(t *testing.T, st *Store, id string) *AgentRecord {
	t.Helper()
	rec, err := st.GetAgent(id)
	if err != nil {
		t.Fatalf("GetAgent(%s): %v", id, err)
	}
	if rec == nil {
		t.Fatalf("GetAgent(%s) = nil", id)
	}
	return rec
}

func ptrString(value string) *string {
	return &value
}

func TestUpsertAgentMovingCwdLeavesOneRecord(t *testing.T) {
	st := New(t.TempDir())
	firstCwd := t.TempDir()
	secondCwd := t.TempDir()
	rec := AgentRecord{ID: "agent-move", Provider: "mock", Cwd: firstCwd, LastStatus: "idle", CreatedAt: "2026-01-01T00:00:00Z"}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	oldPath := st.agentRecordPath(firstCwd, rec.ID)
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatal(err)
	}
	rec.Cwd = secondCwd
	rec.UpdatedAt = "2026-01-02T00:00:00Z"
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old record path survived the move: %v", err)
	}
	list, err := st.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != rec.ID || list[0].Cwd != secondCwd {
		t.Fatalf("list after move = %+v", list)
	}
}

func TestUpdateAgentChangingCwdRemovesOldFile(t *testing.T) {
	st := New(t.TempDir())
	firstCwd := t.TempDir()
	secondCwd := t.TempDir()
	rec := AgentRecord{ID: "agent-update-move", Provider: "mock", Cwd: firstCwd, LastStatus: "idle"}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	oldPath := st.agentRecordPath(firstCwd, rec.ID)
	updated, changed, err := st.UpdateAgent(rec.ID, func(r *AgentRecord) bool {
		r.Cwd = secondCwd
		return true
	})
	if err != nil || !changed || updated == nil || updated.Cwd != secondCwd {
		t.Fatalf("UpdateAgent = %+v %v %v", updated, changed, err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old record path survived the update: %v", err)
	}
	list, err := st.ListAgents()
	if err != nil || len(list) != 1 || list[0].Cwd != secondCwd {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func TestUpsertAgentWriteFailureLeavesExistingRecordIntact(t *testing.T) {
	st := New(t.TempDir())
	firstCwd := t.TempDir()
	secondCwd := t.TempDir()
	rec := AgentRecord{ID: "agent-fail", Provider: "mock", Cwd: firstCwd, LastStatus: "idle", Title: ptrString("before")}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	rec.Cwd = secondCwd
	rec.Title = ptrString("after")
	failFileOnce(st, rec.ID+".json")
	if err := st.UpsertAgent(rec); err == nil {
		t.Fatal("UpsertAgent reported success after write failed")
	}
	saved := mustAgent(t, st, rec.ID)
	if saved.Cwd != firstCwd || saved.Title == nil || *saved.Title != "before" {
		t.Fatalf("failed move changed existing record: %+v", saved)
	}
	list, err := st.ListAgents()
	if err != nil || len(list) != 1 {
		t.Fatalf("failed move left duplicate records: %+v, %v", list, err)
	}
}

func TestAgentDirectoryNameCollisionKeepsRecordsIndependent(t *testing.T) {
	base := t.TempDir()
	firstCwd := filepath.Join(base, "a-b", "c")
	secondCwd := filepath.Join(base, "a", "b-c")
	thirdCwd := filepath.Join(base, "other")
	for _, dir := range []string{firstCwd, secondCwd, thirdCwd} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if ProjectDirNameFromCwd(firstCwd) != ProjectDirNameFromCwd(secondCwd) {
		t.Fatalf("fixture did not collide: %q vs %q", ProjectDirNameFromCwd(firstCwd), ProjectDirNameFromCwd(secondCwd))
	}
	st := New(t.TempDir())
	if err := st.UpsertAgent(AgentRecord{ID: "agent-a", Provider: "mock", Cwd: firstCwd, LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgent(AgentRecord{ID: "agent-b", Provider: "mock", Cwd: secondCwd, LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListAgents()
	if err != nil || len(list) != 2 {
		t.Fatalf("colliding cwd list = %+v, %v", list, err)
	}
	if got := mustAgent(t, st, "agent-a"); got.Cwd != firstCwd {
		t.Fatalf("agent-a cwd = %q", got.Cwd)
	}
	if got := mustAgent(t, st, "agent-b"); got.Cwd != secondCwd {
		t.Fatalf("agent-b cwd = %q", got.Cwd)
	}
	if err := st.DeleteAgent("agent-a"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetAgent("agent-a"); err != nil || got != nil {
		t.Fatalf("agent-a survived delete: %+v, %v", got, err)
	}
	if got := mustAgent(t, st, "agent-b"); got.Cwd != secondCwd {
		t.Fatalf("deleting agent-a touched agent-b: %+v", got)
	}
	b := mustAgent(t, st, "agent-b")
	b.Cwd = thirdCwd
	if err := st.UpsertAgent(*b); err != nil {
		t.Fatal(err)
	}
	if got := mustAgent(t, st, "agent-b"); got.Cwd != thirdCwd {
		t.Fatalf("moved agent-b = %+v", got)
	}
}

func TestAgentListsDeduplicatesAndUpdateCollapsesStaleFiles(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	cwdA, cwdB := t.TempDir(), t.TempDir()
	older := AgentRecord{ID: "dup", Provider: "mock", Cwd: cwdA, LastStatus: "idle", UpdatedAt: "2026-01-01T00:00:00Z", Title: ptrString("old")}
	newer := AgentRecord{ID: "dup", Provider: "mock", Cwd: cwdB, LastStatus: "idle", UpdatedAt: "2026-01-02T00:00:00Z", Title: ptrString("new")}
	writeRawJSONFile(t, filepath.Join(home, "agents", ProjectDirNameFromCwd(cwdA), "dup.json"), older)
	writeRawJSONFile(t, filepath.Join(home, "agents", "dup.json"), newer)

	list, err := st.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Cwd != cwdB || list[0].Title == nil || *list[0].Title != "new" {
		t.Fatalf("deduped list = %+v", list)
	}
	updated, changed, err := st.UpdateAgent("dup", func(rec *AgentRecord) bool {
		rec.Title = ptrString("edited")
		return true
	})
	if err != nil || !changed || updated == nil {
		t.Fatalf("UpdateAgent = %+v %v %v", updated, changed, err)
	}
	paths, err := st.agentRecordPathsLocked("dup")
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != st.agentRecordPath(cwdB, "dup") {
		t.Fatalf("stale agent files survived update: %v", paths)
	}
	saved := mustAgent(t, st, "dup")
	if saved.Title == nil || *saved.Title != "edited" {
		t.Fatalf("saved = %+v", saved)
	}
}

func TestAgentCorruptAndMismatchedRecordsAreIsolated(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	goodCwd := t.TempDir()
	good := AgentRecord{ID: "good", Provider: "mock", Cwd: goodCwd, LastStatus: "idle"}
	if err := st.UpsertAgent(good); err != nil {
		t.Fatal(err)
	}
	agentsDir := filepath.Join(home, "agents")
	if err := os.MkdirAll(filepath.Join(agentsDir, "broken-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "broken-dir", "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	mismatchPath := filepath.Join(agentsDir, "broken-dir", "wrong.json")
	writeRawJSONFile(t, mismatchPath, AgentRecord{ID: "actual", Provider: "mock", Cwd: goodCwd, LastStatus: "idle"})

	list, err := st.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "good" {
		t.Fatalf("list with corrupt records = %+v", list)
	}
	if got, err := st.GetAgent("good"); err != nil || got == nil || got.ID != "good" {
		t.Fatalf("healthy GetAgent = %+v, %v", got, err)
	}
	if updated, changed, err := st.UpdateAgent("good", func(r *AgentRecord) bool { r.Title = ptrString("ok"); return true }); err != nil || !changed || updated == nil {
		t.Fatalf("healthy UpdateAgent = %+v %v %v", updated, changed, err)
	}
	if _, err := st.GetAgent("broken"); err == nil {
		t.Fatal("GetAgent hid a corrupt target record")
	}
	if _, _, err := st.UpdateAgent("broken", func(*AgentRecord) bool { return true }); err == nil {
		t.Fatal("UpdateAgent hid a corrupt target record")
	}
	raw, err := os.ReadFile(filepath.Join(agentsDir, "broken-dir", "broken.json"))
	if err != nil || string(raw) != "{" {
		t.Fatalf("corrupt record overwritten: %q, %v", raw, err)
	}
	if _, err := st.GetAgent("wrong"); err == nil {
		t.Fatal("GetAgent accepted a record whose stored ID differs from its filename")
	}
	latest, err := st.GetAgent("actual")
	if err != nil || latest != nil {
		t.Fatalf("GetAgent found mismatched record under stored ID: %+v, %v", latest, err)
	}
	raw, err = os.ReadFile(mismatchPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded AgentRecord
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded.ID != "actual" {
		t.Fatalf("mismatched record changed: %s (%v)", raw, err)
	}
}

func TestUpsertAndDeleteAgentRejectUnsafeIDs(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	outside := filepath.Join(home, "escaped.json")
	if err := st.UpsertAgent(AgentRecord{ID: "../escaped", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle"}); err == nil {
		t.Fatal("UpsertAgent accepted a path traversal id")
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("path traversal wrote outside agents/: %v", err)
	}
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAgent("../escaped"); err == nil {
		t.Fatal("DeleteAgent accepted a path traversal id")
	}
	if raw, err := os.ReadFile(outside); err != nil || string(raw) != "keep" {
		t.Fatalf("DeleteAgent removed a file outside agents/: %q, %v", raw, err)
	}
	if err := st.UpsertAgent(AgentRecord{ID: "valid", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgent(AgentRecord{ID: "dotdot", Provider: "mock", Cwd: "..", LastStatus: "idle"}); err != nil {
		t.Fatalf("dotdot cwd should stay inside the agents directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "dotdot.json")); !os.IsNotExist(err) {
		t.Fatalf("dotdot cwd escaped the agents directory: %v", err)
	}
	if saved := mustAgent(t, st, "dotdot"); saved.Cwd != ".." {
		t.Fatalf("dotdot record = %+v", saved)
	}
	if got, err := st.GetAgent("../escaped"); err != nil || got != nil {
		t.Fatalf("GetAgent unsafe id = %+v, %v", got, err)
	}
}

func TestDeleteAgentFailureKeepsDeliveryAndInputRecords(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	cwd := t.TempDir()
	rec := AgentRecord{ID: "stuck-agent", Provider: "mock", Cwd: cwd, LastStatus: "idle"}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordAgentInput(rec.ID, AgentInput{Timestamp: "2026-01-01T00:00:00Z", Kind: "message", MessageID: "m1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReserveDelivery(rec.ID, "m1", "digest"); err != nil {
		t.Fatal(err)
	}
	recordPath := st.agentRecordPath(cwd, rec.ID)
	if err := os.Remove(recordPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recordPath, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recordPath, "child", "marker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAgent(rec.ID); err == nil {
		t.Fatal("DeleteAgent ignored an unremovable record")
	}
	inputs, err := st.RecentAgentInputs(rec.ID)
	if err != nil || len(inputs) != 1 || inputs[0].MessageID != "m1" {
		t.Fatalf("failed delete lost inputs: %+v, %v", inputs, err)
	}
	if status, err := st.MessageDelivery(rec.ID, "m1"); err != nil || status != "pending" {
		t.Fatalf("failed delete lost delivery receipt: %q, %v", status, err)
	}
}

func TestDeleteAgentFailureAfterRecordRemovalRestoresRecord(t *testing.T) {
	st := New(t.TempDir())
	cwd := t.TempDir()
	rec := AgentRecord{ID: "restore-delete", Provider: "mock", Cwd: cwd, LastStatus: "idle"}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	blockedInputs := st.inputsPath(rec.ID)
	if err := os.MkdirAll(filepath.Join(blockedInputs, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blockedInputs, "child", "marker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAgent(rec.ID); err == nil {
		t.Fatal("DeleteAgent succeeded despite an unremovable auxiliary path")
	}
	saved := mustAgent(t, st, rec.ID)
	if saved.Cwd != cwd {
		t.Fatalf("failed delete did not restore record: %+v", saved)
	}
	paths, err := st.agentRecordPathsLocked(rec.ID)
	if err != nil || len(paths) != 1 {
		t.Fatalf("failed delete left record paths = %v, %v", paths, err)
	}
}

func TestUnarchiveAgentStaysUniqueAndPreservesFields(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	cwd := t.TempDir()
	archived := "2026-01-01T00:00:00Z"
	rec := AgentRecord{
		ID: "archived-agent", Provider: "mock", Cwd: cwd, LastStatus: "closed",
		Title: ptrString("keep"), Labels: map[string]string{"team": "core"}, ArchivedAt: &archived,
	}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	restored, err := st.UnarchiveAgent(rec.ID)
	if err != nil || restored == nil {
		t.Fatalf("UnarchiveAgent = %+v, %v", restored, err)
	}
	if restored.ArchivedAt != nil || restored.LastStatus != "idle" || restored.Title == nil || *restored.Title != "keep" {
		t.Fatalf("restored record = %+v", restored)
	}
	if !reflect.DeepEqual(restored.Labels, map[string]string{"team": "core"}) {
		t.Fatalf("labels = %+v", restored.Labels)
	}
	paths, err := st.agentRecordPathsLocked(rec.ID)
	if err != nil || len(paths) != 1 {
		t.Fatalf("unarchive left duplicate paths: %v, %v", paths, err)
	}
}

func writeRawJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
