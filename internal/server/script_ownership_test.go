package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/coder/websocket"
)

// The first allocator blocks so a second client can start or stop at a known point.
func TestWorkspaceScriptChild(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_SCRIPT_CHILD") != "1" {
		return
	}
	if os.Getenv("BYSPACE_SCRIPTNAME") == "dev" {
		f, err := os.OpenFile("allocating", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			os.Exit(2)
		}
		f.Close()
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat("release"); err == nil {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					os.Exit(3)
				}
				fmt.Println(ln.Addr().(*net.TCPAddr).Port)
				ln.Close()
				os.Exit(0)
			}
		}
		os.Exit(4)
	}
	if err := os.WriteFile("pid", []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		os.Exit(5)
	}
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat("finish"); err == nil {
			os.Exit(0)
		}
	}
	os.Exit(6)
}

func TestWorkspaceScriptOwnership(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_TEST_SCRIPT_CHILD", "1")
	t.Setenv("BYSPACE_TEST_SCRIPT_EXE", exe)
	command := "\"$BYSPACE_TEST_SCRIPT_EXE\" '-test.run=^TestWorkspaceScriptChild$' --"
	if runtime.GOOS == "windows" {
		command = "& $env:BYSPACE_TEST_SCRIPT_EXE '-test.run=^TestWorkspaceScriptChild$' --"
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	first := dialOpenSession(t, ctx, url, "script-owner")
	second := dialOpenSession(t, ctx, url, "script-contender")
	seed := func(dir string, gated bool) string {
		t.Helper()
		script := map[string]string{"command": command}
		if gated {
			script["type"] = "service"
			script["portScript"] = command
		}
		config, err := json.Marshal(map[string]any{"scripts": map[string]any{"dev": script}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "byspace.json"), config, 0600); err != nil {
			t.Fatal(err)
		}
		_, record, err := srv.Store().EnsureWorkspaceForCwd(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.WriteFile(filepath.Join(dir, "finish"), nil, 0600)
			_ = os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
			srv.stopWorkspaceScript(record.WorkspaceID, "dev")
		})
		return record.WorkspaceID
	}
	send := func(conn *websocket.Conn, id, action string) {
		t.Helper()
		sendSessionFrame(t, ctx, conn, map[string]any{"type": "workspace.script." + action + ".request", "requestId": action, "workspaceId": id, "scriptName": "dev"})
	}
	receive := func(conn *websocket.Conn, action string) map[string]any {
		t.Helper()
		return readUntilSessionType(t, ctx, conn, "workspace.script."+action+".response", "")
	}
	success := func(conn *websocket.Conn, action, want string) string {
		t.Helper()
		p := receive(conn, action)
		script, _ := p["script"].(map[string]any)
		id, _ := script["terminalId"].(string)
		if p["error"] != nil || script["lifecycle"] != want || id == "" {
			t.Fatalf("%s: %+v", action, p)
		}
		return id
	}
	pid := func(dir string) int {
		t.Helper()
		var n int
		waitForCondition(t, 15*time.Second, func() bool {
			raw, _ := os.ReadFile(filepath.Join(dir, "pid"))
			n, _ = strconv.Atoi(string(raw))
			return n > 0 && proc.ProcessAlive(n)
		}, "live script child")
		return n
	}
	a, b := t.TempDir(), t.TempDir()
	alpha, beta := seed(a, true), seed(b, false)
	duplicate := func() {
		t.Helper()
		send(second, alpha, "start")
		p := receive(second, "start")
		msg, _ := p["error"].(string)
		if !strings.Contains(msg, "already running") || p["terminalId"] != nil {
			t.Fatalf("duplicate start: %+v", p)
		}
	}
	send(first, alpha, "start")
	waitForFile(t, filepath.Join(a, "allocating"))
	duplicate()
	if err := os.WriteFile(filepath.Join(a, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	terminalID := success(first, "start", "running")
	owner := pid(a)
	duplicate()
	send(second, beta, "start")
	siblingID := success(second, "start", "running")
	sibling := pid(b)
	send(second, alpha, "stop")
	if success(second, "stop", "stopped") != terminalID {
		t.Fatal("stopped the wrong terminal")
	}
	waitForCondition(t, 5*time.Second, func() bool { return !proc.ProcessAlive(owner) }, "owner exit")
	if !proc.ProcessAlive(sibling) || siblingID == terminalID {
		t.Fatal("sibling workspace lost its script")
	}
	if err := os.WriteFile(filepath.Join(b, "finish"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 10*time.Second, func() bool {
		send(second, beta, "list")
		rows, _ := receive(second, "list")["scripts"].([]any)
		if len(rows) != 1 {
			return false
		}
		row, _ := rows[0].(map[string]any)
		return row["lifecycle"] == "stopped" && row["terminalId"] == siblingID && !proc.ProcessAlive(sibling)
	}, "natural exit")
	if err := os.Remove(filepath.Join(b, "finish")); err != nil {
		t.Fatal(err)
	}
	send(second, beta, "start")
	if success(second, "start", "running") == siblingID {
		t.Fatal("retry reused exited terminal")
	}
	retry := pid(b)
	send(second, beta, "stop")
	success(second, "stop", "stopped")
	waitForCondition(t, 5*time.Second, func() bool { return !proc.ProcessAlive(retry) }, "retry exit")

	// Stop during allocation must cancel the pending launch and release its key.
	pendingDir := t.TempDir()
	pending := seed(pendingDir, true)
	send(first, pending, "start")
	waitForFile(t, filepath.Join(pendingDir, "allocating"))
	send(second, pending, "stop")
	if p := receive(second, "stop"); p["error"] != nil {
		t.Fatalf("cancel: %+v", p)
	}
	if p := receive(first, "start"); p["error"] != context.Canceled.Error() || p["terminalId"] != nil {
		t.Fatalf("canceled start: %+v", p)
	}
	// A second allocator invocation fails on the exclusive marker. Its
	// launch must also release the reservation so the next attempt can run.
	send(first, pending, "start")
	failed := receive(first, "start")
	if msg, _ := failed["error"].(string); !strings.Contains(msg, "port script failed") || failed["terminalId"] != nil {
		t.Fatalf("allocator failure: %+v", failed)
	}
	if err := os.Remove(filepath.Join(pendingDir, "allocating")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pendingDir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	send(first, pending, "start")
	success(first, "start", "running")
	child := pid(pendingDir)
	send(first, pending, "stop")
	success(first, "stop", "stopped")
	waitForCondition(t, 5*time.Second, func() bool { return !proc.ProcessAlive(child) }, "canceled launch retry exit")
}
