package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

// The foreground program keeps a child attached to the PTY. Only the child
// observes the predecessor's actual departure and answers new input.
func TestTerminalSentinel(t *testing.T) {
	if len(os.Args) < 4 || os.Args[2] != "--" {
		return
	}
	time.AfterFunc(75*time.Second, func() { os.Exit(2) })
	if os.Args[3] == "parent" {
		cmd := proc.Command(os.Args[0], "-test.run=^TestTerminalSentinel$", "--", "child", fmt.Sprint(os.Getppid()))
		cmd.Stdout, cmd.Stdin, cmd.Stderr = os.Stdout, os.Stdin, os.Stderr
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	var pid int
	var birth string
	data, err := os.ReadFile("predecessor")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Sscan(string(data), &pid, &birth); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	token := rand.Text()[:10]
	f, err := os.OpenFile("starts", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, token, os.Args[4], os.Getppid(), os.Getpid())
	f.Close()
	fmt.Println("BEGIN-" + token)
	for proc.ProcessStillMatches(pid, birth) {
		time.Sleep(5 * time.Millisecond)
	}
	fmt.Println("GAP-" + token)
	if err := os.WriteFile("gap", []byte(time.Now().UTC().Format(time.RFC3339Nano)), 0600); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.Getwd()
	if cwd != after {
		t.Fatal("directory changed")
	}
	body, err := json.Marshal(map[string]string{
		"terminalId": os.Getenv("BYSPACE_TERMINAL_ID"), "token": os.Getenv("BYSPACE_ACTIVITY_TOKEN"), "state": "working",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(os.Getenv("BYSPACE_TERMINAL_ACTIVITY_URL"), "application/json", bytes.NewReader(body))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatal("activity rejected", err)
	}
	resp.Body.Close()
	fmt.Printf("ACK-%s-%s-%s", token, filepath.Base(after), line)
	select {}
}

func TestTerminalDaemonRestart(t *testing.T) {
	binary := builtBySpace(t)
	addr, home := freeLoopbackAddr(t), isolatedDaemonHome(t)
	for _, k := range []string{"APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, filepath.Join(home, k))
	}
	t.Setenv(daemon.NoLoginRegistrationEnv, "1")
	t.Setenv("PI_COMMAND", providerfixture.Configure(t, home, ""))
	dir := filepath.Join(home, "task")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := proc.Command(binary, "--home", home, "--addr", addr)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock, ok := daemon.ReadPIDLock(home); ok && lock.Listen != nil && *lock.Listen == addr {
			askTheDaemonToStop(t, addr)
			daemon.WaitForShutdown(home, addr, 15*time.Second)
		}
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	waitForHealth(t, addr)
	original, ok := daemon.ReadPIDLock(home)
	if !ok || original.PID != cmd.Process.Pid {
		t.Fatal("unexpected owner")
	}
	if err := os.WriteFile(filepath.Join(dir, "predecessor"), []byte(fmt.Sprint(original.PID, " ", original.ProcessIdentity)), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	connect := func() cliWS {
		ws, err := dialDaemonWSAt(ctx, addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		return ws
	}
	ws := connect()
	request := func(op string, in map[string]any) map[string]any {
		t.Helper()
		in["type"], in["requestId"] = op+".request", rand.Text()
		if err := sendSessionReq(ctx, ws, in); err != nil {
			t.Fatal(err)
		}
		out, err := waitSessionResp(ctx, ws, op+".response", "")
		if err != nil {
			t.Fatal(op, err)
		}
		return out
	}
	create := func() string {
		resp := request("terminal.create", map[string]any{"cwd": dir, "command": os.Args[0], "args": []string{"-test.run=^TestTerminalSentinel$", "--", "parent"}})
		term, _ := resp["terminal"].(map[string]any)
		id, _ := term["id"].(string)
		if id == "" {
			t.Fatalf("create: %v", resp)
		}
		return id
	}
	id := create()
	capture := func(needle string) string {
		t.Helper()
		for limit := time.Now().Add(15 * time.Second); ; {
			out := fmt.Sprint(request("terminal.capture", map[string]any{"terminalId": id})["lines"])
			if strings.Contains(out, needle) {
				return out
			}
			if time.Now().After(limit) {
				t.Fatalf("missing %q in %q", needle, out)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	capture("BEGIN-")
	starts := func() string {
		b, err := os.ReadFile(filepath.Join(dir, "starts"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := starts()
	var token string
	var pids [3]int
	if _, err := fmt.Sscan(before, &token, &pids[0], &pids[1], &pids[2]); err != nil {
		t.Fatal(err)
	}
	var births [3]string
	for i, p := range pids {
		births[i] = proc.CaptureProcessIdentity(p)
		if births[i] == "" {
			t.Fatal("no birth", p)
		}
	}
	t.Log("owner", original.PID, "worker/foreground/child", pids, births, token)
	request("daemon.restart", map[string]any{})
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	waitForHealth(t, addr)
	next, ok := daemon.ReadPIDLock(home)
	if !ok || next.PID == original.PID {
		t.Fatal("no replacement")
	}
	ws = connect()
	gapTime, err := os.ReadFile(filepath.Join(dir, "gap"))
	if err != nil {
		t.Fatal(err)
	}
	t.Log("new owner", next.PID, "emitted after predecessor exit", string(gapTime), "replacement lock", next.StartedAt)
	for i, p := range pids {
		if proc.CaptureProcessIdentity(p) != births[i] {
			t.Fatalf("original process %d lost", p)
		}
	}
	gap := capture("GAP-" + token)
	if !strings.Contains(gap, "BEGIN-"+token) {
		t.Fatal("lost scrollback", gap)
	}
	request("terminal.input", map[string]any{"terminalId": id, "message": map[string]any{"type": "input", "data": "fresh\r"}})
	t.Log("activity accepted", capture("ACK-"+token+"-task-fresh"))
	if starts() != before || len(strings.Fields(before)) != 4 {
		t.Fatal("replayed command")
	}
	stop := proc.Command(binary, "daemon", "stop", "--home", home)
	if out, err := stop.CombinedOutput(); err != nil {
		t.Fatalf("CLI Stop: %v %s", err, out)
	}
	for i, p := range pids {
		if proc.ProcessStillMatches(p, births[i]) {
			t.Fatalf("Stop left process %d", p)
		}
	}
}

func TestDaemonStopCancelsWorkerTransfer(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := isolatedDaemonHome(t)
	t.Setenv("BYSPACE_HOST", freeLoopbackAddr(t))
	t.Setenv("LOCALAPPDATA", t.TempDir())
	host, err := home.GetOrCreateServerID(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := daemon.AcquirePIDLock(dir, daemon.PIDLockInfo{PID: os.Getpid(), ServerID: host})
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.RemovePID(dir, lock)
	owner, err := terminal.NewWorkers(dir, binary, "dev", lock)
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	s, err := owner.Start(terminal.StartOptions{ID: "stop-gap", Cwd: dir, Command: node, Args: []string{"-e", "process.stdin.resume()"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	birth := proc.CaptureProcessIdentity(s.Pid())
	if err = owner.Seal(s); err != nil {
		t.Fatal(err)
	}
	if err = owner.Commit([]*terminal.Session{s}); err != nil {
		t.Fatal(err)
	}
	daemon.RemovePID(dir, lock)
	defer terminal.StopPending(dir)
	if err = runDaemonCmd("dev", []string{"stop", "--home", dir}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if birth == "" || proc.ProcessStillMatches(s.Pid(), birth) {
		t.Fatal("Stop left the pending transfer running")
	}
}
