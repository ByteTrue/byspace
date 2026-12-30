package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/pathutil"
)

func TestDiscoverProjects(t *testing.T) {
	base := t.TempDir()
	folder := func(parts ...string) string {
		dir := filepath.Join(base, filepath.Join(parts...))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	repo := folder("repo")
	runGitOut(t, repo, "init")
	runGitOut(t, repo, "-c", "user.name=Test", "-c", "user.email=t@example.org", "commit", "--allow-empty", "-m", "init")
	linked := filepath.Join(base, "linked")
	runGitOut(t, repo, "worktree", "add", "-b", "topic", linked)
	managed := folder("worktrees")
	leftover := folder("worktrees", "old")
	if err := os.WriteFile(filepath.Join(leftover, ".git"), []byte("gitdir: "+filepath.ToSlash(repo)+"/.git/worktrees/old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	active := folder("active")
	now := time.Now()
	sessions := []sdk.ImportableSession{}
	for i, cwd := range []string{folder("repo", "nested"), linked, folder("worktrees", "old", "nested"), folder("repo-other"), folder("plain"), active, folder("worktrees", "orphan"), filepath.Join(base, "missing"), folder("helper"), folder("expired")} {
		sessions = append(sessions, sdk.ImportableSession{Cwd: cwd, LastActivityAt: now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339Nano)})
	}
	sessions[8].Title = "Generate metadata for a coding agent based on the user prompt."
	sessions[9].LastActivityAt = now.Add(-31 * 24 * time.Hour).Format(time.RFC3339Nano)
	query := NewProjectDiscovery(now, managed, []string{active}, nil)
	got := query.Include(t.Context(), sessions)
	if len(got) != 3 || got[0].SessionCount != 3 || !pathutil.AreEquivalent(got[0].RootPath, repo) || got[1].Name != "repo-other" || got[2].Name != "plain" {
		t.Fatalf("suggestions = %+v", got)
	}
}

func TestDiscoverProjectsAccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	f := newSessionScopeFixture(t)
	history := t.TempDir()
	if _, err := f.srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"pi": map[string]any{"enabled": true, "options": map[string]any{"sessionDir": history}},
	}}); err != nil {
		t.Fatal(err)
	}
	visible := filepath.Join(f.dirA, "visible")
	hidden := filepath.Join(f.dirB, "hidden")
	for _, dir := range []string{visible, hidden} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		id := filepath.Base(dir)
		writeConfiguredSessionFile(t, filepath.Join(history, id+".jsonl"), string(mustJSONServer(t, map[string]any{"type": "session", "version": 3, "id": id, "cwd": dir, "timestamp": time.Now().UTC().Format(time.RFC3339)}))+"\n"+`{"type":"message","id":"u1","message":{"role":"user","content":[{"type":"text","text":"private transcript"}]}}`+"\n")
	}
	discover := map[string]any{"type": "project.discover.request", "requestId": "discover"}
	sendSessionFrame(t, f.ctx, f.ownerWS, discover)
	owner := readSessionResponseForRequest(t, f.ctx, f.ownerWS, "project.discover.response", "discover")
	if len(owner["suggestions"].([]any)) != 2 || !strings.Contains(string(mustJSONServer(t, owner)), "hidden") {
		t.Fatalf("owner discovery = %+v", owner)
	}
	sendSessionFrame(t, f.ctx, f.scopedWS, discover)
	kind, payload := readSessionResponseForTestRequest(t, f.ctx, f.scopedWS, "discover")
	if kind != "project.discover.response" {
		t.Fatalf("discovery: %s %+v", kind, payload)
	}
	rows := payload["suggestions"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["name"] != "visible" || strings.Contains(string(mustJSONServer(t, payload)), "hidden") {
		t.Fatalf("scoped result: %+v", payload)
	}
	expectScopedAccessDenied(t, f, map[string]any{"type": "project.add.request", "requestId": "hidden", "cwd": hidden})
	for _, permissions := range [][]string{{}, {"workspace.read"}} {
		client := dialConnectedClient(t, f.ctx, f.wsURL, connectedClientsDialHello{clientID: fmt.Sprint("reader", len(permissions)), clientType: "browser", sessionPermissions: permissions}, "")
		request := discover
		if len(permissions) > 0 {
			request = map[string]any{"type": "project.add.request", "requestId": "read-only", "cwd": hidden}
		}
		sendSessionFrame(t, f.ctx, client, request)
		kind, payload := readSessionResponseForTestRequest(t, f.ctx, client, request["requestId"].(string))
		if kind != "status" || payload["status"] != "error" || strings.Contains(string(mustJSONServer(t, payload)), "hidden") {
			t.Fatalf("denied: %s %+v", kind, payload)
		}
	}
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{"type": "project.list.request", "requestId": "check"})
	if list := readSessionResponseForRequest(t, f.ctx, f.ownerWS, "project.list.response", "check"); len(list["projects"].([]any)) != 2 {
		t.Fatalf("unexpected registration: %+v", list)
	}
}

func TestDiscoverProjectsBoundsAndAliases(t *testing.T) {
	now := time.Now()
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	session := func(cwd string, age time.Duration) sdk.ImportableSession {
		return sdk.ImportableSession{Cwd: cwd, LastActivityAt: now.Add(-age).Format(time.RFC3339Nano)}
	}
	batch := make([]sdk.ImportableSession, 501)
	batch[0] = session(home, 0)
	batch[1] = session(filepath.VolumeName(root)+string(filepath.Separator), 0)
	for i := 0; i < 22; i++ {
		dir := filepath.Join(root, fmt.Sprintf("folder-%02d", i))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		batch[i+2] = session(dir, time.Duration(i+1)*time.Minute)
	}
	batch[499] = session(filepath.ToSlash(batch[2].Cwd), time.Minute)
	batch[500] = session(root, 0)
	query := NewProjectDiscovery(now, filepath.Join(home, "worktrees"), nil, nil)
	rows := query.Include(t.Context(), batch)
	if len(rows) != 20 || rows[0].Name != "folder-00" || rows[0].SessionCount != 2 || rows[19].Name != "folder-19" {
		t.Fatalf("bounded snapshot = %+v", rows)
	}
	rows = query.Include(t.Context(), []sdk.ImportableSession{session(batch[2].Cwd, 0)})
	if len(rows) != 20 || rows[0].SessionCount != 3 {
		t.Fatalf("second provider snapshot = %+v", rows)
	}
}
