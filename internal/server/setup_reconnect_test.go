package server

import (
	"context"
	"net/http/httptest"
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
 if (fs.realpathSync.native(process.env.BYSPACE_WORKTREE_PATH) !== fs.realpathSync.native(process.cwd()) || process.env.BYSPACE_WORKSPACE_SETUP !== "1") throw Error("wrong checkout");
 fs.appendFileSync("starts","x");
 console.log("fixture output");
 const timer=setInterval(()=>{if(fs.existsSync("finish"))clearInterval(timer)},20);
 setTimeout(()=>process.exit(2),15000).unref();`)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn := dialOpenSession(t, ctx, url, "setup")
	call := func(op string) map[string]any {
		t.Helper()
		return sendSessionAwait(t, ctx, conn, map[string]any{"type": "workspace.setup." + op + ".request", "workspaceId": ws.WorkspaceID, "requestId": op}, "workspace.setup."+op+".response")
	}
	start := func() {
		t.Helper()
		if response := call("run"); response["started"] != true {
			t.Fatal(response)
		}
	}
	status := func() map[string]any {
		snap, _ := call("get_status")["snapshot"].(map[string]any)
		return snap
	}
	wait := func(want string) {
		t.Helper()
		waitForCondition(t, 15*time.Second, func() bool { return status()["status"] == want }, "setup "+want)
	}
	start()
	waitForCondition(t, 15*time.Second, func() bool {
		if snap := status(); snap["status"] == "failed" {
			t.Fatalf("setup failed before marker: %v", snap)
		}
		_, err := os.Stat(filepath.Join(root, "starts"))
		return err == nil
	}, "setup process start")
	_ = conn.CloseNow()
	conn = dialOpenSession(t, ctx, url, "setup")
	start()
	if snap := status(); snap["status"] != "running" {
		t.Fatal(snap)
	}
	put("finish", "")
	wait("failed")
	failed := status()
	command := failed["detail"].(map[string]any)["commands"].([]any)[0].(map[string]any)
	if failed["status"] != "failed" || command["exitCode"] != float64(7) || !strings.Contains(command["log"].(string), "fixture output") {
		t.Fatal(failed)
	}
	put("byspace.json", `{"worktree":{"setup":["node fixture.cjs"]}}`)
	start()
	wait("completed")
	if snap := status(); snap["status"] != "completed" {
		t.Fatal(snap)
	}
	if data, err := os.ReadFile(filepath.Join(root, "starts")); err != nil || string(data) != "xx" {
		t.Fatalf("starts %q: %v", data, err)
	}
}
