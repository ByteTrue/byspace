package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/coder/websocket"
)

func sendCreateBySpaceWorktreeRequestOverWS(
	t *testing.T,
	ctx context.Context,
	ws *websocket.Conn,
	request map[string]any,
) map[string]any {
	t.Helper()
	request["type"] = "workspace.worktree.create.request"
	sendSessionFrame(t, ctx, ws, request)
	return readUntilSessionType(t, ctx, ws, "workspace.worktree.create.response", "")
}

func TestCreateBySpaceWorktreeNameContextOmittedOrString(t *testing.T) {
	cases := []struct {
		name        string
		nameContext string
		include     bool
	}{
		{name: "omitted"},
		{name: "string", include: true, nameContext: "Investigate flaky test"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			repo := t.TempDir()
			gitInit(t, repo)

			ctx, wsURL := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, wsURL, "worktree-name-context-"+tc.name)

			requestID := "wt_name_context_" + tc.name
			slug := "ctx-" + tc.name
			request := map[string]any{
				"requestId":    requestID,
				"cwd":          repo,
				"worktreeSlug": slug,
				"action":       "branch-off",
			}
			if tc.include {
				request["nameContext"] = tc.nameContext
			}

			payload := sendCreateBySpaceWorktreeRequestOverWS(t, ctx, ws, request)
			if payload["requestId"] != requestID {
				t.Fatalf("requestId = %v, want %q", payload["requestId"], requestID)
			}
			if payload["error"] != nil {
				t.Fatalf("unexpected workspace.worktree.create.response error: %+v", payload)
			}
			if workspace, ok := payload["workspace"].(map[string]any); !ok || workspace == nil {
				t.Fatalf("workspace = %v, want created workspace", payload["workspace"])
			}

			workspaces, err := srv.store.ListWorkspaces()
			if err != nil {
				t.Fatal(err)
			}
			if len(workspaces) != 1 {
				t.Fatalf("workspaces = %+v, want exactly 1 created worktree", workspaces)
			}
			created := workspaces[0]
			if created.Kind != "worktree" {
				t.Fatalf("workspace kind = %q, want worktree", created.Kind)
			}
			if created.Branch == nil || *created.Branch != slug {
				t.Fatalf("workspace branch = %v, want %q", created.Branch, slug)
			}
			if info, err := os.Stat(created.Cwd); err != nil || !info.IsDir() {
				t.Fatalf("created worktree directory %q unavailable: info=%v err=%v", created.Cwd, info, err)
			}
		})
	}
}

func TestCreateBySpaceWorktreeRejectsNonStringNameContext(t *testing.T) {
	cases := []struct {
		name  string
		value any
	}{
		{name: "object", value: map[string]any{"prompt": "Investigate flaky test"}},
		{name: "number", value: 42},
		{name: "boolean", value: true},
		{name: "array", value: []any{"Investigate flaky test"}},
		{name: "null", value: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			repo := t.TempDir()
			gitInit(t, repo)

			ctx, wsURL := directHelloGate(t, srv)
			ws := dialOpenSession(t, ctx, wsURL, "worktree-bad-name-context-"+tc.name)

			requestID := "wt_bad_name_context_" + tc.name
			payload := sendCreateBySpaceWorktreeRequestOverWS(t, ctx, ws, map[string]any{
				"requestId":    requestID,
				"cwd":          repo,
				"worktreeSlug": "bad-ctx-" + tc.name,
				"action":       "branch-off",
				"nameContext":  tc.value,
			})
			if payload["requestId"] != requestID {
				t.Fatalf("requestId = %v, want %q", payload["requestId"], requestID)
			}
			if payload["errorCode"] != "invalid_request" || payload["error"] != "nameContext must be a string" {
				t.Fatalf("expected invalid_request naming the invalid field, got %+v", payload)
			}
			if payload["workspace"] != nil {
				t.Fatalf("workspace = %+v, want nil on invalid nameContext", payload["workspace"])
			}

			workspaces, err := srv.store.ListWorkspaces()
			if err != nil {
				t.Fatal(err)
			}
			if len(workspaces) != 0 {
				t.Fatalf("workspaces = %+v, want none created for invalid nameContext", workspaces)
			}
			projects, err := srv.store.ListProjects()
			if err != nil {
				t.Fatal(err)
			}
			if len(projects) != 0 {
				t.Fatalf("projects = %+v, want none created for invalid nameContext", projects)
			}
			if _, err := os.Stat(filepath.Join(srv.homeDir, "worktrees")); !os.IsNotExist(err) {
				t.Fatalf("worktrees directory exists after rejected request: err=%v", err)
			}
		})
	}
}

func TestCreateBySpaceWorktreeRejectsMalformedRequestField(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)

	ctx, wsURL := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, wsURL, "worktree-malformed-request")

	requestID := "wt_malformed_request"
	payload := sendCreateBySpaceWorktreeRequestOverWS(t, ctx, ws, map[string]any{
		"requestId":         requestID,
		"cwd":               repo,
		"worktreeSlug":      "malformed-request",
		"action":            "branch-off",
		"firstAgentContext": "not-an-object",
	})
	if payload["requestId"] != requestID {
		t.Fatalf("requestId = %v, want %q", payload["requestId"], requestID)
	}
	if errText, _ := payload["error"].(string); errText == "" {
		t.Fatalf("error = %v, want a request failure", payload["error"])
	}
	if payload["workspace"] != nil {
		t.Fatalf("workspace = %+v, want nil on malformed request", payload["workspace"])
	}
	workspaces, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 0 {
		t.Fatalf("workspaces = %+v, want none created for malformed request", workspaces)
	}
	projects, err := srv.store.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 0 {
		t.Fatalf("projects = %+v, want none created for malformed request", projects)
	}
	if _, err := os.Stat(filepath.Join(srv.homeDir, "worktrees")); !os.IsNotExist(err) {
		t.Fatalf("worktrees directory exists after malformed request: err=%v", err)
	}
}
