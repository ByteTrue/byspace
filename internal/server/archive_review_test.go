package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func reviewWorkspace(t *testing.T, s *Server, id string, review any, force bool) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	if review == "preview" {
		fields := map[string]any{"type": "workspace.archive.preview.request", "workspaceId": id, "requestId": "check"}
		if force {
			fields["force"] = true
		}
		s.handleSessionMessage(t.Context(), sink, request(t, fields))
		return decodeLastSessionPayload(t, sink, "workspace.archive.preview.response")
	}
	s.handleWorkspaceMutation(t.Context(), sink, archiveCommitOperation, request(t, map[string]any{"workspaceId": id, "requestId": "check", "review": review, "force": force}))()
	return decodeLastSessionPayload(t, sink, "workspace.archive.commit.response")
}

func TestArchiveReviewDoesNotCommit(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	reply := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)
	if reply["archivedAt"] != nil || reply["error"] != nil || reply["impact"] == nil {
		t.Fatalf("preview mutated or missing: %+v", reply)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveReviewRejectsChangedDiscard(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "new.txt")
	if err := os.WriteFile(file, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	reply := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)
	impact := reply["impact"].(map[string]any)
	if err := os.WriteFile(file, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	result := reviewWorkspace(t, s, w.WorkspaceID, impact["revision"], true)
	if result["error"] == nil || result["archivedAt"] != nil {
		t.Fatalf("changed discard accepted: %+v", result)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "edited" {
		t.Fatalf("late edit lost %q %v", data, err)
	}
}

func TestProjectRemovalReviewKeepsDirtyWorktree(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	project, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	remove := func(review any) map[string]any {
		sink := &recordingSink{}
		if review == "preview" {
			s.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "project.remove.preview.request", "projectId": project.ProjectID, "requestId": "remove"}))
			return decodeLastSessionPayload(t, sink, "project.remove.preview.response")
		}
		s.handleProjectRemove(t.Context(), sink, request(t, map[string]any{"type": "project.remove.commit.request", "projectId": project.ProjectID, "requestId": "remove", "review": review}))
		return decodeLastSessionPayload(t, sink, "project.remove.commit.response")
	}
	file := filepath.Join(path, "new.txt")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	reply := remove("preview")
	impact, ok := reply["impact"].(map[string]any)
	if !ok || reply["accepted"] != nil {
		t.Fatalf("project preview mutated or missing: %+v", reply)
	}
	row := impact["workspaces"].([]any)[0].(map[string]any)
	if row["workspaceId"] != w.WorkspaceID || row["dirty"] != true || row["dispose"] != false {
		t.Fatalf("wrong risk %+v", row)
	}
	if err := os.WriteFile(file, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := remove(impact["revision"]); got["accepted"] != false {
		t.Fatalf("stale removal %+v", got)
	}
	fresh := remove("preview")["impact"].(map[string]any)
	if got := remove(fresh["revision"]); got["accepted"] != true {
		t.Fatalf("confirmed removal %+v", got)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "edited" {
		t.Fatalf("removed file %s %v", data, err)
	}
}

func TestArchiveReviewScopeAndLateWriter(t *testing.T) {
	f := newSessionScopeFixture(t)
	expectScopedAccessDenied(t, f, map[string]any{"type": "workspace.archive.preview.request", "requestId": "deny_archive_review", "workspaceId": f.workspaceB.WorkspaceID})
	expectScopedAccessDenied(t, f, map[string]any{"type": "project.remove.preview.request", "requestId": "deny_remove_review", "projectId": f.projectB.ProjectID})
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "workspace.archive.preview.request", "requestId": "inspect", "workspaceId": f.workspaceA.WorkspaceID})
	reply := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "workspace.archive.preview.response", "inspect")
	impact, ok := reply["impact"].(map[string]any)
	if !ok {
		t.Fatalf("preview: %+v", reply)
	}
	f.createTerminal(t, f.dirA, f.workspaceA.WorkspaceID)
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": archiveCommitOperation, "requestId": "late", "workspaceId": f.workspaceA.WorkspaceID, "review": impact["revision"]})
	rejected := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "workspace.archive.commit.response", "late")
	if rejected["error"] == nil || rejected["archivedAt"] != nil {
		t.Fatalf("late writer was not rejected: %+v", rejected)
	}
	if w, ok := f.srv.workspaceRecord(f.workspaceA.WorkspaceID); !ok || w.ArchivedAt != nil {
		t.Fatalf("workspace changed: %+v", w)
	}
}

func TestArchiveReviewScheduledRunHasNoDisposalRights(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	seedKeptLocalRuns(t, home, dir)
	s := newIsolatedTestServer(t, home)
	schedule, err := s.store.GetSchedule("synthetic")
	if err != nil {
		t.Fatal(err)
	}
	a, b := *schedule.Runs[0].WorkspaceID, *schedule.Runs[1].WorkspaceID
	preview := reviewWorkspace(t, s, a, "preview", false)
	impact := preview["impact"].(map[string]any)
	rows := impact["workspaces"].([]any)
	if len(rows) != 1 {
		t.Fatalf("leaked siblings: %+v", rows)
	}
	row := rows[0].(map[string]any)
	if row["agents"] != float64(1) || row["workspaceId"] != a || row["dispose"] != false || row["shared"] != true {
		t.Fatalf("wrong preview %+v", row)
	}
	if got := reviewWorkspace(t, s, a, impact["revision"], true); got["error"] == nil {
		t.Fatalf("forced run archive accepted: %+v", got)
	}
	if got := reviewWorkspace(t, s, a, impact["revision"], false); got["error"] != nil || got["archivedAt"] == nil {
		t.Fatalf("archive: %+v", got)
	}
	if workspaceByID(t, s, b).ArchivedAt != nil {
		t.Fatal("sibling archived")
	}
}

func TestArchiveReviewUnreadableRegistry(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	writeCorruptHomeJSON(t, s.homeDir, filepath.Join("projects", "workspaces.json"))
	release, err := s.reserveWorkspaceWriterStart("wks_any", t.TempDir())
	if release != nil {
		release()
	}
	if err == nil || !strings.Contains(err.Error(), "workspaces.json") {
		t.Errorf("terminal start ignored registry failure: %v", err)
	}
	reply := reviewWorkspace(t, s, "wks_any", "preview", false)
	if msg, _ := reply["error"].(string); !strings.Contains(msg, "workspaces.json") || reply["impact"] != nil {
		t.Fatalf("preview did not report registry failure: %+v", reply)
	}
}

func TestArchiveReviewRejectsMissingRevisionAndLegacyPreview(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	p, w, err := s.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, reviewed := range []bool{true, false} {
		archive, remove := "workspace.archive", "project.remove"
		msg := map[string]any{"workspaceId": w.WorkspaceID, "requestId": "archive"}
		project := map[string]any{"projectId": p.ProjectID, "requestId": "remove"}
		if reviewed {
			archive += ".commit"
			remove += ".commit"
		} else {
			msg["review"] = "preview"
			project["review"] = "preview"
		}
		msg["type"] = archive + ".request"
		project["type"] = remove + ".request"
		sink := &recordingSink{}
		s.handleWorkspaceMutation(t.Context(), sink, archive+".request", request(t, msg))()
		if result := decodeLastSessionPayload(t, sink, archive+".response"); result["error"] == nil || result["archivedAt"] != nil {
			t.Fatalf("bad request archived: %+v", result)
		}
		s.handleSessionMessage(t.Context(), sink, request(t, project))
		if result := decodeLastSessionPayload(t, sink, remove+".response"); result["error"] == nil || result["accepted"] != false {
			t.Fatalf("bad request removed: %+v", result)
		}
	}
	if current, ok := s.workspaceRecord(w.WorkspaceID); !ok || current.ArchivedAt != nil {
		t.Fatal("invalid request changed Workspace")
	}
}

func TestArchiveReviewMalformed(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	_, w, err := s.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{nil, "", true, "preview ", "bad", 123} {
		if reply := reviewWorkspace(t, s, w.WorkspaceID, value, false); reply["error"] == nil || reply["archivedAt"] != nil {
			t.Fatalf("invalid review %v: %+v", value, reply)
		}
	}
	if reply := reviewWorkspace(t, s, w.WorkspaceID, "preview", true); reply["error"] == nil {
		t.Fatalf("force preview: %+v", reply)
	}
}

func TestArchiveReviewCleanWorktree(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	preview := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)
	revision := preview["impact"].(map[string]any)["revision"]
	if got := reviewWorkspace(t, s, w.WorkspaceID, revision, true); got["error"] == nil {
		t.Fatalf("clean preview authorized force: %+v", got)
	}
	reply := reviewWorkspace(t, s, w.WorkspaceID, revision, false)
	if reply["archivedAt"] == nil || reply["directoryLeftBehind"] != nil || reply["error"] != nil {
		t.Fatalf("clean archive: %+v", reply)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("checkout retained: %v", err)
	}
}

func TestArchiveReviewRetainsChangesAfterCommit(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "work.txt")
	if err := os.WriteFile(file, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	preview := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)
	revision := preview["impact"].(map[string]any)["revision"]
	onWorkspaceRemoval(t, s, w.WorkspaceID, func() {
		if err := os.WriteFile(file, []byte("after"), 0600); err != nil {
			t.Error(err)
		}
	})
	reply := reviewWorkspace(t, s, w.WorkspaceID, revision, true)
	if reply["archivedAt"] == nil || reply["directoryLeftBehind"] == nil || reply["error"] != nil {
		t.Fatalf("must report committed with retained checkout: %+v", reply)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "after" {
		t.Fatalf("lost late edit %q %v", data, err)
	}
}

func TestArchiveReviewRejectsLateWorktreeLock(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "work.txt")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	preview := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)
	revision := preview["impact"].(map[string]any)["revision"]
	runGitOut(t, path, "worktree", "lock", "--reason", "keep for review", path)
	reply := reviewWorkspace(t, s, w.WorkspaceID, revision, true)
	if reply["archivedAt"] != nil || reply["error"] == nil {
		t.Fatalf("discard crossed new lock: %+v", reply)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatalf("lost locked file %q %v", data, err)
	}
}

func TestArchiveReviewRejectsReplacedCheckout(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(path, "edit.txt")
	if err := os.WriteFile(file, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	revision := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)["impact"].(map[string]any)["revision"]
	if err := os.Rename(path, path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(path, os.DirFS(path+"-original")); err != nil {
		t.Fatal(err)
	}
	reply := reviewWorkspace(t, s, w.WorkspaceID, revision, true)
	if reply["error"] == nil || reply["archivedAt"] != nil {
		t.Fatalf("discarded replacement: %+v", reply)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep" {
		t.Fatalf("replacement lost %q %v", data, err)
	}
}

func TestArchiveReviewBlocksTerminalDuringRetirement(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	revision := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)["impact"].(map[string]any)["revision"]
	var startErr error
	onWorkspaceRemoval(t, s, w.WorkspaceID, func() {
		_, startErr = s.commands().createTerminal(t.Context(), terminalCreateInput{Cwd: path})
	})
	reply := reviewWorkspace(t, s, w.WorkspaceID, revision, false)
	if reply["error"] != nil || reply["archivedAt"] == nil || startErr != errReviewChanged {
		t.Fatalf("archive: %+v terminal start: %v", reply, startErr)
	}
}

func TestArchiveReviewReplacementTurn(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	_, w, err := s.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := store.AgentRecord{ID: "writer", WorkspaceID: w.WorkspaceID, Cwd: w.Cwd}
	plan := store.ArchivePlan{Agents: []store.AgentRecord{a}, Workspaces: []store.WorkspaceRecord{w}}
	revision := func(runtime string) string {
		mp := &managedAgent{runtimeID: runtime}
		mp.turns.record("turn_1", turnRunning, "")
		s.mu.Lock()
		s.agents[a.ID] = mp
		s.mu.Unlock()
		impact, err := s.inspectArchive(t.Context(), plan, nil)
		s.mu.Lock()
		delete(s.agents, a.ID)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		return impact.Revision
	}
	if revision("first") == revision("second") {
		t.Fatal("restarted turn reused approval")
	}
}

func TestArchiveReviewExternalTerminal(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	path := createTestWorktree(t, s)
	_, w, err := s.ensureWorkspaceForCwd(path)
	if err != nil {
		t.Fatal(err)
	}
	revision := reviewWorkspace(t, s, w.WorkspaceID, "preview", false)["impact"].(map[string]any)["revision"]
	term, err := s.commands().createTerminal(t.Context(), terminalCreateInput{Cwd: path})
	if err != nil {
		t.Fatal(err)
	}
	defer s.commands().killTerminal(term["id"].(string))
	reply := reviewWorkspace(t, s, w.WorkspaceID, revision, false)
	if reply["archivedAt"] != nil || reply["error"] == nil {
		t.Fatalf("archived checkout with new external terminal: %+v", reply)
	}
}

func TestArchiveReviewSetupOverlap(t *testing.T) {
	s := newWorktreeArchiveTestServer(t)
	_, w, err := s.ensureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plan := store.ArchivePlan{Workspaces: []store.WorkspaceRecord{w}}
	release, err := s.reserveArchiveWriters(plan)
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.reserveWorkspaceSetup(w.WorkspaceID)
	release()
	if err == nil || run != nil {
		t.Error("setup admitted during retirement")
	}
	if run == nil {
		run, err = s.reserveWorkspaceSetup(w.WorkspaceID)
		if err != nil || run == nil {
			t.Fatal("setup failed after releasing reservation", err)
		}
	}
	defer func() {
		s.setupRunsMu.Lock()
		delete(s.setupRuns, w.WorkspaceID)
		close(run.done)
		s.setupRunsMu.Unlock()
	}()
	if impact, err := s.inspectArchive(t.Context(), plan, nil); err == nil || impact != nil {
		t.Fatal("permitted active setup")
	}
}

func TestArchiveReviewOutOfScopeTerminal(t *testing.T) {
	f := newSessionScopeFixture(t)
	f.createTerminal(t, f.dirB, f.workspaceA.WorkspaceID)
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{"type": "workspace.archive.preview.request", "requestId": "outside", "workspaceId": f.workspaceA.WorkspaceID})
	reply := readSessionResponseForRequest(t, f.ctx, f.scopedWS, "workspace.archive.preview.response", "outside")
	if reply["impact"] != nil || reply["error"] == nil {
		t.Fatalf("scoped preview exposed another directory: %+v", reply)
	}
}
