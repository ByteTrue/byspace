package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectConfigRevision(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := t.TempDir()
	gitInit(t, root)
	file := filepath.Join(root, "byspace.json")
	put := func(contents string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(op string, revision, config any) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.handleProjectConfig(t.Context(), sink, "project.config."+op+".request", request(t, map[string]any{"requestId": op, "repoRoot": root, "expectedRevision": revision, "config": config}))
		return decodeLastSessionPayload(t, sink, "project.config."+op+".response")
	}
	read := func() map[string]any { return call("read", nil, nil) }
	put(`{"worktree":{"setup":123}}`)
	if result := read(); result["ok"] != false || result["error"].(map[string]any)["code"] != "invalid_project_config" {
		t.Fatalf("invalid setup: %v", result)
	}
	put(`{"custom":"keep"}`)
	initial := read()
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	assertStale := func(rev any) {
		t.Helper()
		result := call("write", rev, map[string]any{})
		if result["ok"] != false || result["error"].(map[string]any)["code"] != "stale_project_config" {
			t.Fatalf("stale save: %v", result)
		}
	}
	assertStale(initial["revision"])
	missing := read()
	put(`{"custom":"external"}`)
	assertStale(missing["revision"])
	assertStale(initial["revision"])
	latest := read()
	config := latest["config"].(map[string]any)
	config["worktree"] = map[string]any{"setup": []string{"echo ready"}}
	if result := call("write", latest["revision"], config); result["ok"] != true {
		t.Fatal(result)
	}
	if saved := read()["config"].(map[string]any); saved["custom"] != "external" || saved["worktree"] == nil {
		t.Fatal(saved)
	}
}

// This covers explicit refresh on one live connection. It makes no guarantee
// about filesystem notifications while the watched directory is missing.
func TestLateProjectConfigRefresh(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := filepath.Join(t.TempDir(), "late")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	_, ws, err := srv.store.EnsureWorkspaceForCwd(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	client := addTestClient(srv)
	defer removeTestClient(srv, client)
	file := filepath.Join(root, "byspace.json")
	check := func(want string) {
		t.Helper()
		result, err := srv.queries().workspaceScripts(ws.WorkspaceID)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if len(result.Scripts) != 0 {
				t.Fatal(result)
			}
			return
		}
		if len(result.Scripts) != 1 || result.Scripts[0]["scriptName"] != want {
			t.Fatal(result)
		}
	}
	check("")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ raw, name string }{
		{`{"scripts":{"one":{"command":"echo one"}}}`, "one"},
		{`{`, ""},
		{`{"scripts":{"two":{"command":"echo two"}}}`, "two"},
	} {
		if err := os.WriteFile(file, []byte(step.raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(step.name)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	check("")
}
