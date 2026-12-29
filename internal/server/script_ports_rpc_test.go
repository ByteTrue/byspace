package server

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func seedPortService(t *testing.T, f scriptRPCFixture, dir string, options map[string]any) string {
	t.Helper()
	id := f.seed(dir, false)
	path := filepath.Join(dir, "byspace.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Scripts map[string]map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	script := config.Scripts["dev"]
	script["type"] = "service"
	for k, v := range options {
		script[k] = v
	}
	raw, err = json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return id
}

func portCommand(t *testing.T, port int) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_TEST_PORT_HELPER", "1")
	t.Setenv("BYSPACE_TEST_PORT_BINARY", exe)
	return portScriptHelperCommand(strconv.Itoa(port))
}

func TestWorkspaceScriptPortCollision(t *testing.T) {
	f := newScriptRPCFixture(t)
	port, err := pickFreePort()
	if err != nil {
		t.Fatal(err)
	}
	options := map[string]any{"portScript": portCommand(t, port)}
	a, b := t.TempDir(), t.TempDir()
	alpha, beta := seedPortService(t, f, a, options), seedPortService(t, f, b, options)
	f.send(f.first, alpha, "start")
	f.send(f.second, beta, "start")
	one, two := f.receive(f.first, "start"), f.receive(f.second, "start")
	if one["error"] != nil {
		one, two = two, one
		a, b = b, a
		alpha, beta = beta, alpha
	}
	assertServicePort(t, one, port)
	f.pid(a)
	if two["error"] == nil {
		t.Fatalf("both children live (%d, %d) before bind: %+v %+v", f.pid(a), f.pid(b), one, two)
	}
	assertPortRejection(t, two, "already assigned")
	assertPortHandoff(t, f, alpha, beta, port)
}

func assertPortHandoff(t *testing.T, f scriptRPCFixture, alpha, beta string, port int) {
	t.Helper()
	f.send(f.first, alpha, "stop")
	f.success(f.first, "stop", "stopped")
	f.send(f.second, beta, "start")
	assertServicePort(t, f.receive(f.second, "start"), port)
}

func assertPortRejection(t *testing.T, p map[string]any, reason string) {
	t.Helper()
	msg, _ := p["error"].(string)
	if !strings.Contains(msg, reason) {
		t.Fatalf("expected %q: %+v", reason, p)
	}
	if p["terminalId"] != nil {
		t.Fatalf("rejected start got a terminal: %+v", p)
	}
}

func assertServicePort(t *testing.T, p map[string]any, port int) {
	t.Helper()
	script, _ := p["script"].(map[string]any)
	running := p["error"] == nil && script["lifecycle"] == "running"
	if !running {
		t.Fatalf("expected service to start: %+v", p)
	}
	if script["port"] != float64(port) {
		t.Fatalf("want running on %d: %+v", port, p)
	}
}

func seedRangeAndPortScript(t *testing.T, f scriptRPCFixture, port int) (string, string) {
	t.Helper()
	alpha := seedPortService(t, f, t.TempDir(), map[string]any{"portRange": strconv.Itoa(port)})
	beta := seedPortService(t, f, t.TempDir(), map[string]any{"portScript": portCommand(t, port)})
	return alpha, beta
}

func TestWorkspaceScriptPortRangeOwnership(t *testing.T) {
	f := newScriptRPCFixture(t)
	port, err := pickFreePort()
	if err != nil {
		t.Fatal(err)
	}
	alpha, beta := seedRangeAndPortScript(t, f, port)
	f.send(f.first, alpha, "start")
	assertServicePort(t, f.receive(f.first, "start"), port)
	f.send(f.second, beta, "start")
	p := f.receive(f.second, "start")
	assertPortRejection(t, p, "already assigned")
	assertPortHandoff(t, f, alpha, beta, port)
	f.send(f.first, alpha, "start")
	p = f.receive(f.first, "start")
	assertPortRejection(t, p, "no free port")
}

func TestWorkspaceScriptPortDefaultRestart(t *testing.T) {
	f := newScriptRPCFixture(t)
	alpha := seedPortService(t, f, t.TempDir(), nil)
	start := func() int {
		t.Helper()
		f.send(f.first, alpha, "start")
		p := f.receive(f.first, "start")
		script, _ := p["script"].(map[string]any)
		port, _ := script["port"].(float64)
		if p["error"] != nil {
			t.Fatal(p["error"])
		}
		if port <= 0 {
			t.Fatalf("expected default port: %+v", p)
		}
		return int(port)
	}
	stop := func() {
		t.Helper()
		f.send(f.first, alpha, "stop")
		f.success(f.first, "stop", "stopped")
	}
	port := start()
	stop()
	if got := start(); got != port {
		t.Fatalf("restart changed free port %d to %d", port, got)
	}
	beta := seedPortService(t, f, t.TempDir(), map[string]any{"port": port})
	f.send(f.second, beta, "start")
	p := f.receive(f.second, "start")
	assertPortRejection(t, p, "already assigned")
	stop()
	f.send(f.second, beta, "start")
	assertServicePort(t, f.receive(f.second, "start"), port)
	if got := start(); got == port {
		t.Fatalf("reused port %d after reassignment", port)
	}
}

// An unreserved external listener is valid output from a project allocator.
// Listener health is a separate question from ownership of this grant.
func TestWorkspaceScriptPortExternalListener(t *testing.T) {
	f := newScriptRPCFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	alpha, beta := seedRangeAndPortScript(t, f, port)
	f.send(f.first, alpha, "start")
	p := f.receive(f.first, "start")
	assertPortRejection(t, p, "no free port")
	f.send(f.second, beta, "start")
	assertServicePort(t, f.receive(f.second, "start"), port)
	contender := seedPortService(t, f, t.TempDir(), map[string]any{"port": port})
	f.send(f.first, contender, "start")
	assertPortRejection(t, f.receive(f.first, "start"), "already assigned")
}

func TestWorkspaceScriptPortFailedLaunch(t *testing.T) {
	f := newScriptRPCFixture(t)
	port, err := pickFreePort()
	if err != nil {
		t.Fatal(err)
	}
	options := map[string]any{"port": port}
	alpha, beta := seedPortService(t, f, t.TempDir(), options), seedPortService(t, f, t.TempDir(), options)
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	f.send(f.first, alpha, "start")
	p := f.receive(f.first, "start")
	t.Setenv("PATH", path)
	assertPortRejection(t, p, "executable file not found")
	f.send(f.second, beta, "start")
	assertServicePort(t, f.receive(f.second, "start"), port)
}
