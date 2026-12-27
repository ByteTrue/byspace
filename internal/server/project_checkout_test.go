package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestProjectCheckoutMatchesAcrossDirectoryHistoryDetailAndWorkspace(t *testing.T) {
	root := t.TempDir()
	main := t.TempDir()
	branch := "feature"
	for _, tc := range []struct {
		kind, projectKind string
		owned             bool
		want              map[string]any
	}{
		{"directory", "non_git", false, map[string]any{
			"isGit": false, "currentBranch": nil, "remoteUrl": nil, "worktreeRoot": nil,
			"isBySpaceOwnedWorktree": false, "mainRepoRoot": nil,
		}},
		{"local_checkout", "git", false, map[string]any{
			"isGit": true, "currentBranch": branch, "remoteUrl": nil, "worktreeRoot": root,
			"isBySpaceOwnedWorktree": false, "mainRepoRoot": main,
		}},
		{"worktree", "git", true, map[string]any{
			"isGit": true, "currentBranch": branch, "remoteUrl": nil, "worktreeRoot": root,
			"isBySpaceOwnedWorktree": true, "mainRepoRoot": main,
		}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			prj := store.ProjectRecord{ProjectID: "prj", RootPath: main, Kind: tc.projectKind, DisplayName: "Project"}
			ws := store.WorkspaceRecord{
				WorkspaceID: "ws", ProjectID: prj.ProjectID, Cwd: root, Kind: tc.kind,
				WorktreeRoot: &root, MainRepoRoot: &main, Branch: &branch, IsBySpaceOwnedWorktree: tc.owned,
			}
			agent := ordinaryAgentRecord("agt_placement", ws.WorkspaceID, "idle")
			agent.Cwd = filepath.Join(root, "pkg")
			if err := srv.store.UpsertProject(prj); err != nil {
				t.Fatal(err)
			}
			if err := srv.store.UpsertWorkspace(ws); err != nil {
				t.Fatal(err)
			}
			if err := srv.store.UpsertAgent(agent); err != nil {
				t.Fatal(err)
			}

			check := func(source, cwd string, checkout any) {
				t.Helper()
				tc.want["cwd"] = cwd
				if !reflect.DeepEqual(checkout, tc.want) {
					t.Errorf("%s checkout = %+v, want %+v", source, checkout, tc.want)
				}
			}
			for _, operation := range []struct{ request, response, name string }{{
				"agent.list.request", "agent.list.response", "fetch_agents",
			}, {
				"agent.history.list.request", "agent.history.list.response", "fetch_agent_history",
			}} {
				sink := &recordingSink{}
				srv.handleFetchAgents(context.Background(), sink, operation.request, json.RawMessage(`{"requestId":"placement"}`))
				payload := lastSessionPayload[struct {
					Entries []struct {
						Project struct{ Checkout map[string]any }
					}
				}](t, sink, operation.response)
				if len(payload.Entries) != 1 {
					t.Fatalf("%s entries = %+v", operation.name, payload.Entries)
				}
				check(operation.name, agent.Cwd, payload.Entries[0].Project.Checkout)
			}
			check("detail", agent.Cwd, srv.buildProjectPlacementForRecord(agent)["checkout"])
			check("workspace", ws.Cwd, buildWorkspaceDescriptor(ws, prj)["project"].(map[string]any)["checkout"])
		})
	}
}
