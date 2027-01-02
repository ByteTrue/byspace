package main_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

var binary string

// Exercise the actual installed executable, including its child process roles.
// No PATH, ambient deployment settings or developer home are inherited.
func TestMain(m *testing.M) {
	// Resolve macOS /var and Windows short profile names. Use the same canonical
	// workspace root as the daemon when sending cwd-bound requests.
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		tmp, err := filepath.EvalSymlinks(os.TempDir())
		if err != nil {
			panic(err)
		}
		for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
			if err := os.Setenv(key, tmp); err != nil {
				panic(err)
			}
		}
	}
	dir, err := os.MkdirTemp("", "byspace-cli-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "byspace.exe")
	build := exec.Command("go", "build", "-o", binary, ".")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type fixture struct {
	*testing.T
	home string
	env  []string
}

func isolated(t *testing.T) *fixture {
	root := t.TempDir()
	f := &fixture{t, filepath.Join(root, "isolated"), []string{"HOME=" + root, "USERPROFILE=" + root, "PATH=" + root, "TMPDIR=" + root, "TEMP=" + root, "TMP=" + root}}
	return f
}

func (f *fixture) cmd(args ...string) *exec.Cmd {
	format := "--json"
	// These integration fixtures inspect the complete first-page descriptors.
	if len(args) == 2 && (args[0] == "workspace" || args[0] == "project") && args[1] == "ls" {
		format = "--raw-json"
	}
	cmd := exec.Command(binary, append([]string{format, "--home", f.home}, args...)...)
	cmd.Env = f.env
	return cmd
}

func (f *fixture) ok(args ...string) map[string]any {
	f.Helper()
	b, err := f.cmd(args...).CombinedOutput()
	if err != nil {
		f.Fatalf("%v: %s %s", args, b, err)
	}
	var result map[string]any
	if err := json.Unmarshal(b, &result); err != nil {
		f.Fatalf("%v: %s %s", args, b, err)
	}
	return result
}

func TestObservationDoesNotCreateHome(t *testing.T) {
	f := isolated(t)
	if got := f.ok("status"); got["localDaemon"] != "stopped" || got["connectedDaemon"] != "not_probed" || got["configuredListen"] != "127.0.0.1:6867" {
		t.Fatal(got)
	}
	if got := f.ok("daemon", "config", "get", "features.webUi.enabled"); got["set"] != false {
		t.Fatal(got)
	}
	if _, err := os.Stat(f.home); !os.IsNotExist(err) {
		t.Fatal("observation wrote local state")
	}
}

func TestManagedLifecycle(t *testing.T) {
	f := isolated(t)
	f.env = append(f.env, "BYSPACE_LISTEN=invalid", "BYSPACE_WEB_UI_ENABLED=true", "BYSPACE_RELAY_ENABLED=true")
	if saved := f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0"); saved["action"] != "saved" || saved["applied"] != false {
		t.Fatal(saved)
	}
	started := f.ok("start", "--timeout", "10")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	status := f.ok("daemon", "status")
	if status["localDaemon"] != "running" || status["pid"] != started["pid"] || status["workerPid"] == status["pid"] || status["workerPid"] == nil || status["connectedDaemon"] != "reachable" || status["webUiEnabled"] != false || status["relayEnabled"] != false {
		t.Fatal(status)
	}
	if again := f.ok("daemon", "start"); again["action"] != "already_running" || again["pid"] != started["pid"] {
		t.Fatal(again)
	}
	addr := started["listen"].(string)
	f.request(addr, "/api/health", 200)
	f.request(addr, "/", 404)
	if stopped := f.ok("daemon", "stop", "--timeout", "3"); stopped["action"] != "stopped" {
		t.Fatal(stopped)
	}
	if got := f.ok("status"); got["localDaemon"] != "stopped" {
		t.Fatal(got)
	}
}

func (f *fixture) request(addr, path string, status int) string {
	f.Helper()
	c := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := c.Get("http://" + addr + path)
	if err != nil {
		f.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		f.Fatalf("%s: wanted %d, got %s", path, status, res.Status)
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		f.Fatal(err)
	}
	return string(b)
}

func TestReloadFromSDK(t *testing.T) {
	f, addr := startPrivate(t)
	owner, info := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if info["features"].(record)["daemonConfigReload"] != true {
		t.Fatal("SDK cannot request reload")
	}
	invite := rpc(t, owner, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Reader", "targetPermissions": []string{"daemon.read"}}, "access.invitation.create.response")
	reader, _ := invited(t, addr, invite["token"])
	file := filepath.Join(f.home, "config.json")
	save := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	original, err := os.ReadFile(file)
	var doc record
	if err != nil || json.Unmarshal(original, &doc) != nil {
		t.Fatal("cannot read fixture configuration")
	}
	daemon := doc["daemon"].(record)
	daemon["listen"], daemon["terminalProfiles"] = "[::1]:0", []string{}
	changed, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	save(string(changed))
	request := record{"type": "daemon.config.reload.request"}
	if rpc(t, reader, request, "rpc_error")["code"] != "permission_denied" {
		t.Fatal("read-only peer could reload configuration")
	}
	report := rpc(t, owner, request, "daemon.config.reload.response")
	if report["requestId"] != "call" || report["restartCommand"] != nil ||
		fmt.Sprint(report["appliedPaths"]) != "[daemon.terminalProfiles]" ||
		fmt.Sprint(report["restartRequiredPaths"]) != "[daemon.listen]" || report["overrideControlledPaths"] == nil {
		t.Fatal(report)
	}
	save("{")
	if rpc(t, owner, request, "rpc_error")["code"] != "handler_error" {
		t.Fatal("invalid config acknowledged")
	}
	if got := f.ok("status"); got["listen"] != addr || fmt.Sprint(got["terminalProfiles"]) != "[]" {
		t.Fatal(got)
	}
}

func TestReloadAndRestart(t *testing.T) {
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("start")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	before := f.ok("status")
	set := func(key, value string) map[string]any { return f.ok("daemon", "config", "set", key, value) }
	if got := set("daemon.terminalProfiles", "[]"); fmt.Sprint(got["appliedPaths"]) != "[daemon.terminalProfiles]" {
		t.Fatal(got)
	}
	if got := f.ok("status"); fmt.Sprint(got["terminalProfiles"]) != "[]" {
		t.Fatal(got)
	}
	if got := set("daemon.listen", "[::1]:0"); fmt.Sprint(got["restartRequiredPaths"]) != "[daemon.listen]" {
		t.Fatal(got)
	}
	if got := f.ok("daemon", "reload"); fmt.Sprint(got["restartRequiredPaths"]) != "[daemon.listen]" {
		t.Fatal(got)
	}
	if got := f.ok("status"); got["listen"] != before["listen"] || got["configuredListen"] != "[::1]:0" || got["workerPid"] != before["workerPid"] {
		t.Fatal(got)
	}
	after := f.ok("daemon", "restart", "--timeout", "10")
	if after["supervisorPid"] != before["pid"] || after["previousWorkerPid"] != before["workerPid"] || after["workerPid"] == before["workerPid"] {
		t.Fatal(after)
	}
	if got := f.ok("status"); !strings.HasPrefix(got["listen"].(string), "[::1]:") || got["serverId"] == nil || got["serverId"] != before["serverId"] {
		t.Fatal(got)
	}
}

func TestOnboardAndDeploymentOverrides(t *testing.T) {
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.mcp.enabled", "false")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	f.ok("onboard", "--listen", "127.0.0.1:0", "--voice", "disable", "--no-relay")
	if got := f.ok("daemon", "config", "get", "daemon.mcp.enabled"); got["value"] != false {
		t.Fatal(got)
	}
	f.ok("daemon", "stop")
	f.env = append(f.env, "BYSPACE_LISTEN=127.0.0.1:0", "BYSPACE_WEB_UI_ENABLED=false", "BYSPACE_HOSTNAMES=.example.test", "BYSPACE_TRUSTED_PROXIES=off", "BYSPACE_CORS_ORIGINS=https://app.example.test")
	foreground := f.cmd("daemon", "run")
	var log bytes.Buffer
	stdout, err := foreground.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	foreground.Stderr = &log
	if err := foreground.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { foreground.Process.Kill(); foreground.Wait() })
	if s, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || !strings.HasPrefix(s, "Listening on 127.0.0.1:") {
		t.Fatal(s, err)
	}
	for k, v := range map[string]string{"daemon.listen": "127.0.0.3:0", "features.webUi.enabled": "true", "daemon.trustedProxies": "true"} {
		saved := f.ok("daemon", "config", "set", k, v)
		if fmt.Sprint(saved["overrideControlledPaths"]) != "["+k+"]" {
			t.Fatal(saved)
		}
	}
	f.ok("daemon", "config", "set", "daemon.hostnames", `["custom.invalid"]`)
	f.ok("daemon", "config", "set", "daemon.cors.allowedOrigins", `["https://local.invalid"]`)
	f.ok("restart")
	got := f.ok("status")
	if !strings.HasPrefix(got["listen"].(string), "127.0.0.1:") || got["configuredListen"] != "127.0.0.3:0" || got["webUiEnabled"] != false || fmt.Sprint(got["trustedProxies"]) != "[]" || fmt.Sprint(got["hostnames"]) != "[custom.invalid .example.test]" || fmt.Sprint(got["corsAllowedOrigins"]) != "[https://local.invalid https://app.example.test]" {
		t.Fatal(got)
	}
	f.ok("daemon", "stop")
	if err := foreground.Wait(); err != nil {
		t.Fatal(err, log.String())
	}
}

func TestBrowserAdmission(t *testing.T) {
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	started := f.ok("start")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	addr := started["listen"].(string)
	f.request(addr, "/api/status", 401)
	c, _, err := (&websocket.Dialer{HandshakeTimeout: 3 * time.Second}).Dial("ws://"+addr+"/ws", http.Header{"Origin": []string{"http://" + addr}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	err = c.WriteJSON(map[string]any{"type": "hello", "clientType": "browser", "clientId": "test", "protocolVersion": 1, "capabilities": map[string]bool{"evolvable_hello_rejection": true}})
	if err != nil {
		t.Fatal(err)
	}
	var frame map[string]any
	if err := c.ReadJSON(&frame); err != nil || frame["type"] != "hello.rejected" || frame["reason"] != "auth_required" {
		t.Fatal(frame, err)
	}
	if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, 4401) {
		t.Fatal(err)
	}
}

func TestEmbeddedWeb(t *testing.T) {
	if _, err := os.Stat("../../internal/web/bundle/dist/index.html"); os.IsNotExist(err) {
		t.Skip("prepare Expo first with go generate ./internal/web")
	}
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	started := f.ok("start")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	saved := f.ok("daemon", "config", "set", "features.webUi.enabled", "true")
	if fmt.Sprint(saved["restartRequiredPaths"]) != "[features.webUi.enabled]" {
		t.Fatal(saved)
	}
	f.request(started["listen"].(string), "/", 404)
	addr := f.ok("restart")["listen"].(string)
	root := f.request(addr, "/", 200)
	if !strings.Contains(root, "/_expo/static/") || !strings.Contains(root, `"listen":"`+addr+`"`) {
		t.Fatal("missing Expo export or daemon connection hint")
	}
	if got := f.request(addr, "/h/example/agent/123", 200); got != root {
		t.Fatal("SPA deep link returned a different app")
	}
	f.request(addr, "/.well-known/oauth-protected-resource", 404)
	f.request(addr, "/mcp", 404)
	f.request(addr, "/api/status", 401)
}

func (f *fixture) fails(code string, args ...string) {
	f.Helper()
	b, err := f.cmd(args...).CombinedOutput()
	if err == nil || !strings.Contains(string(b), code) {
		f.Fatalf("%v: want %s, got %s (%v)", args, code, b, err)
	}
}

func TestOwnershipConflictsAndWorkerCrash(t *testing.T) {
	a, b := isolated(t), isolated(t)
	a.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	a.ok("start")
	t.Cleanup(func() { a.cmd("daemon", "stop").Run(); b.cmd("daemon", "stop").Run() })
	before := a.ok("status")
	addr := before["listen"].(string)
	b.ok("daemon", "config", "set", "daemon.listen", addr)
	b.fails("DAEMON_START_FAILED", "start", "--timeout", "5")
	b.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	b.ok("start")
	b.ok("daemon", "config", "set", "daemon.listen", addr)
	b.fails("RESTART_NOT_CONFIRMED", "restart", "--timeout", "5")
	if err := os.WriteFile(filepath.Join(b.home, "byspace.pid"), []byte(fmt.Sprintf(`{"pid":%.0f,"listen":"%s"}`, before["pid"], addr)), 0600); err != nil {
		t.Fatal(err)
	}
	b.ok("daemon", "stop")
	if got := a.ok("status"); got["workerPid"] != before["workerPid"] {
		t.Fatal(got)
	}
	a.request(addr, "/api/health", 200)
	process, err := os.FindProcess(int(before["workerPid"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		if b, err := a.cmd("status").Output(); err == nil {
			var got map[string]any
			if json.Unmarshal(b, &got) == nil && got["pid"] == before["pid"] && got["workerPid"] != nil && got["workerPid"] != before["workerPid"] {
				a.request(got["listen"].(string), "/api/health", 200)
				return
			}
		}
	}
	t.Fatal("worker was not recovered")
}

func TestConfigFailureLeavesLastSafeState(t *testing.T) {
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.fails("daemon.listen", "daemon", "config", "set", "daemon.listen", "false")
	f.fails("features.webUi.enabled", "daemon", "config", "set", "features.webUi.enabled", "1")
	f.fails("TARGET_AMBIGUOUS", "daemon", "stop", "--host", "localhost")
	f.fails("REMOVED_LAUNCH_OPTION", "start", "--web-ui")
	if got := f.ok("daemon", "config", "get", "daemon.listen"); got["value"] != "127.0.0.1:0" {
		t.Fatal(got)
	}
	f.ok("start")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	active := f.ok("status")
	file := filepath.Join(f.home, "config.json")
	if err := os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	f.fails("Invalid JSON", "daemon", "reload")
	f.request(active["listen"].(string), "/api/health", 200)
	f.ok("daemon", "stop")
	f.fails("Invalid JSON", "start")
	original := []byte(`{"version":1,"daemon":{"listen":"127.0.0.1:0"},"pluginsEnabled":true,"plugins":{"guard":{"enabled":true,"required":true}}}`)
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	f.fails("required plugin", "start")
	if b, err := os.ReadFile(file); err != nil || !bytes.Equal(b, original) {
		t.Fatal("modified mandatory plugin config", err)
	}
}

func TestPrivateHomeAndInvalidProxy(t *testing.T) {
	f := isolated(t)
	old := filepath.Join(filepath.Dir(f.home), ".paseo")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(old, "config.json")
	if err := os.WriteFile(file, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	f.env = append(f.env, "PASEO_HOME="+old, "PASEO_LISTEN=invalid", "PASEO_WEB_UI_ENABLED=true", "https_proxy=socks5://fixture:SHOULD_NOT_APPEAR@127.0.0.1:9")
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	started := f.ok("start")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	f.request(started["listen"].(string), "/api/health", 200)
	logs, err := os.ReadFile(started["logPath"].(string))
	if err != nil || !bytes.Contains(bytes.ToLower(logs), []byte("https_proxy")) || bytes.Contains(logs, []byte("SHOULD_NOT_APPEAR")) {
		t.Fatal("proxy warning missing or unredacted", err)
	}
	cmd := exec.Command(binary, "start", "--home", old)
	cmd.Env = f.env
	if out, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(out, []byte("TARGET_INVALID")) {
		t.Fatal(string(out), err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "unchanged" {
		t.Fatal("original installation changed", err)
	}
}

func TestHumanCLIGuidance(t *testing.T) {
	f := isolated(t)
	human := func(args ...string) string {
		cmd := exec.Command(binary, args...)
		cmd.Env = append(f.env, "BYSPACE_HOME="+f.home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		return string(out)
	}
	if help := human("--help"); !strings.Contains(help, "byspace daemon run") || !strings.Contains(help, "onboard") {
		t.Fatal(help)
	}
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	if got := human("start"); !strings.Contains(got, "Started: PID ") || !strings.Contains(got, "Logs: ") {
		t.Fatal(got)
	}
	f.ok("daemon", "config", "set", "features.webUi.enabled", "true")
	if got := human("daemon", "reload"); !strings.Contains(got, "features.webUi.enabled") || !strings.Contains(got, "byspace daemon restart") {
		t.Fatal(got)
	}
	if got := human("daemon", "stop", "--force"); !strings.Contains(got, "stopped") {
		t.Fatal(got)
	}
}

func TestSecondaryListenerAndHostPolicy(t *testing.T) {
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	primary := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	extra, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	secondary := extra.Addr().String()
	extra.Close()
	saved := f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0,"+secondary)
	if fmt.Sprint(saved["appliedPaths"]) != "[daemon.listen]" || fmt.Sprint(saved["restartRequiredPaths"]) != "[]" {
		t.Fatal(saved)
	}
	f.request(secondary, "/api/health", 200)
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	check := func(expected int) {
		req, _ := http.NewRequest("GET", "http://"+secondary+"/api/health", nil)
		req.Host = "custom.example.test"
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != expected {
			t.Fatal(resp.Status)
		}
	}
	check(403)
	f.ok("daemon", "config", "set", "daemon.hostnames", `[".example.test"]`)
	check(200)
	saved = f.ok("daemon", "config", "set", "daemon.listen", "localhost:0")
	if fmt.Sprint(saved["restartRequiredPaths"]) != "[daemon.listen]" {
		t.Fatal(saved)
	}
	if resp, err := client.Get("http://" + secondary + "/api/health"); err == nil {
		resp.Body.Close()
		t.Fatal("removed listener still live")
	}
	f.request(primary, "/api/health", 200)
}

func TestManagedConcurrentStartAndMalformedConfig(t *testing.T) {
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	launches := make(chan map[string]any, 3)
	for range 3 {
		go func() {
			out, err := f.cmd("start").Output()
			if err != nil {
				launches <- nil
				return
			}
			var got map[string]any
			json.Unmarshal(out, &got)
			launches <- got
		}()
	}
	var pid any
	starts := 0
	for range 3 {
		resp := <-launches
		if resp == nil || pid != nil && pid != resp["pid"] {
			t.Fatal(resp)
		}
		pid = resp["pid"]
		if resp["action"] == "started" {
			starts++
		}
	}
	if starts != 1 {
		t.Fatal("expected one new supervisor", starts)
	}
	if err := os.WriteFile(filepath.Join(f.home, "config.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := f.ok("status"); got["pid"] != pid || got["configurationError"] == nil {
		t.Fatal(got)
	}
	f.ok("daemon", "stop")
}

func TestMissingWebExportFailsClosed(t *testing.T) {
	if _, err := os.Stat("../../internal/web/bundle/dist/index.html"); !os.IsNotExist(err) {
		t.Skip("this executable contains an Expo export")
	}
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("daemon", "config", "set", "features.webUi.enabled", "true")
	t.Cleanup(func() { f.cmd("daemon", "stop").Run() })
	f.fails("embedded Expo export missing", "start", "--timeout", "10")
	if got := f.ok("status"); got["localDaemon"] != "stopped" {
		t.Fatal(got)
	}
}
