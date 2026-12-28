package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetupReconnectRetry(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := t.TempDir()
	_, ws, err := srv.store.EnsureWorkspaceForCwd(root)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("byspace.json", `{"worktree":{"setup":["node fixture.cjs; exit 7"]}}`)
	put("fixture.cjs", `const fs=require("fs");
 if (process.env.BYSPACE_WORKTREE_PATH !== process.cwd() || process.env.BYSPACE_WORKSPACE_SETUP !== "1") throw Error("wrong checkout");
 fs.appendFileSync("starts","x");
 console.log("fixture output");
 const timer=setInterval(()=>{if(fs.existsSync("finish"))clearInterval(timer)},20);
 setTimeout(()=>process.exit(2),15000).unref();`)
	call := func(op string) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.handleWorkspaceSetupProject(t.Context(), sink, "workspace.setup."+op+".request", request(t, map[string]any{"workspaceId": ws.WorkspaceID, "requestId": op}))
		return decodeLastSessionPayload(t, sink, "workspace.setup."+op+".response")
	}
	start := func() {
		t.Helper()
		if response := call("run"); response["started"] != true {
			t.Fatal(response)
		}
	}
	status := func() map[string]any { return call("get_status")["snapshot"].(map[string]any) }
	wait := func() {
		t.Helper()
		waitForCondition(t, 15*time.Second, func() bool {
			srv.setupRunsMu.Lock()
			defer srv.setupRunsMu.Unlock()
			return srv.setupRuns[ws.WorkspaceID] == nil
		}, "setup process finished")
	}
	start()
	waitForFile(t, filepath.Join(root, "starts"))
	start()
	if snap := status(); snap["status"] != "running" {
		t.Fatal(snap)
	}
	put("finish", "")
	wait()
	failed := status()
	command := failed["detail"].(map[string]any)["commands"].([]any)[0].(map[string]any)
	if failed["status"] != "failed" || command["exitCode"] != float64(7) || !strings.Contains(command["log"].(string), "fixture output") {
		t.Fatal(failed)
	}
	put("byspace.json", `{"worktree":{"setup":["node fixture.cjs"]}}`)
	start()
	wait()
	if snap := status(); snap["status"] != "completed" {
		t.Fatal(snap)
	}
	if data, err := os.ReadFile(filepath.Join(root, "starts")); err != nil || string(data) != "xx" {
		t.Fatalf("starts %q: %v", data, err)
	}
}
