package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

// A restart is only proven by a live, different pid.
//
// The old daemon deletes its pid lock before it closes the listener, so a health answer seen while
// the lock is gone used to count as "restarted" — the CLI printed `restarted pid=0` and returned
// while the process it was asked to replace was still the one answering.
func TestAwaitDaemonRestartNeedsALiveDifferentPID(t *testing.T) {
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","serverId":"srv_test"}`))
	}))
	defer health.Close()
	addr := strings.TrimPrefix(health.URL, "http://")

	homeDir := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// The handover window: lock gone, the old process still answering.
	if _, restarted := awaitDaemonRestart(addr, homeDir, os.Getpid(), 300*time.Millisecond); restarted {
		t.Fatal("a missing pid lock was accepted as proof of a restart")
	}

	// A lock whose process is gone is not proof either.
	if err := daemon.WritePID(homeDir, 1<<30); err != nil {
		t.Fatal(err)
	}
	if _, restarted := awaitDaemonRestart(addr, homeDir, os.Getpid(), 300*time.Millisecond); restarted {
		t.Fatal("a dead pid was accepted as proof of a restart")
	}

	// The successor: alive, and not the pid we replaced.
	if err := daemon.WritePID(homeDir, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	pid, restarted := awaitDaemonRestart(addr, homeDir, 0, 2*time.Second)
	if !restarted || pid != os.Getpid() {
		t.Fatalf("expected the live successor to be accepted, got pid=%d restarted=%v", pid, restarted)
	}
}

// lifecycleDaemon is an isolated in-process daemon the CLI finds the way it finds a real one:
// through the pid lock its home recorded. A test plays the process owner: it reads the daemon's
// control channel and decides what answers on the address afterwards, the way a restart's
// successor or a stopped daemon does.
type lifecycleDaemon struct {
	addr    string
	home    string
	serving atomic.Value
	asks    chan server.ControlRequest
}

func startLifecycleDaemon(t *testing.T, version string) *lifecycleDaemon {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	homeDir := daemonHome(t)
	t.Setenv("BYSPACE_HOME", homeDir)
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: homeDir, Version: version}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	d := &lifecycleDaemon{home: homeDir, asks: make(chan server.ControlRequest, 4)}
	d.serving.Store(http.HandlerFunc(srv.ServeHTTP))
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.serving.Load().(http.HandlerFunc)(w, r)
	}))
	t.Cleanup(host.Close)
	d.addr = strings.TrimPrefix(host.URL, "http://")
	// This daemon is the only one the CLI may dial: an address it cannot reach must never fall
	// through to the daemon on the default port.
	t.Setenv("BYSPACE_HOST", d.addr)
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case req := <-srv.ControlRequests():
				d.asks <- req
			case <-done:
				return
			}
		}
	}()
	return d
}

// record writes the pid lock the CLI reads to find this daemon.
func (d *lifecycleDaemon) record(pid int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return daemon.WritePIDLock(d.home, daemon.PIDLockInfo{PID: pid, ExeName: filepath.Base(exe), Listen: &d.addr})
}

// playOwner runs act when the daemon hands its next control ask over, the way the process that
// owns the daemon does, and reports the ask it was handed.
func (d *lifecycleDaemon) playOwner(t *testing.T, act func(server.ControlRequest)) <-chan server.ControlRequest {
	t.Helper()
	asked := make(chan server.ControlRequest, 1)
	go func() {
		req := <-d.asks
		act(req)
		asked <- req
	}()
	return asked
}

// standInEnv marks the child that stands in for the process a restart replaced.
const standInEnv = "BYSPACE_CLI_STAND_IN"

// TestCLIProcessStandIn is not a test of anything: run as a child with standInEnv set, it is a
// process that does nothing until it is killed. `daemon restart` reports success only once a
// different, live pid answers on the address, and a test needs a second live process to stand in
// for the one that was replaced.
func TestCLIProcessStandIn(t *testing.T) {
	if os.Getenv(standInEnv) != "1" {
		t.Skip("runs only as the stand-in child")
	}
	time.Sleep(time.Minute)
}

// liveOtherProcess starts a process that is not this one and returns its pid.
func liveOtherProcess(t *testing.T) int {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestCLIProcessStandIn$")
	cmd.Env = append(os.Environ(), standInEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	return cmd.Process.Pid
}

// unsetEnv removes an environment variable for the duration of a test, so what a command reports
// does not depend on the shell it was run from.
func unsetEnv(t *testing.T, name string) {
	t.Helper()
	if previous, present := os.LookupEnv(name); present {
		_ = os.Unsetenv(name)
		t.Cleanup(func() { _ = os.Setenv(name, previous) })
	}
}

// An unrelated PID must not be reported as the owner just because it is alive.
func TestDaemonCommandsDoNotTrustAForeignPID(t *testing.T) {
	d := startLifecycleDaemon(t, "test")
	if err := daemon.WritePIDLock(d.home, daemon.PIDLockInfo{PID: os.Getpid(), Hostname: "other-host", Listen: &d.addr}); err != nil {
		t.Fatal(err)
	}
	if daemonBelongsToHome(d.home) {
		t.Error("a lock from a different host was reported as a local process")
	}
	if addr, pid := runningDaemonAddr(d.addr, d.home); addr != d.addr || pid != 0 {
		t.Errorf("health matched but the process did not: got %s pid=%d", addr, pid)
	}
	var out, errOut bytes.Buffer
	if code := Main("test", []string{"daemon", "start", "--home", d.home, "--addr", d.addr}, &out, &errOut); code != 0 {
		t.Fatalf("daemon start failed (%d): %s", code, errOut.String())
	}
	if strings.Contains(out.String(), fmt.Sprintf("pid=%d ", os.Getpid())) {
		t.Fatalf("start attributed a foreign lock to a local process: %s", out.String())
	}
}

// A matching executable is not enough when the recorded address serves a different home.
func TestStopRunningChecksThePublishedListener(t *testing.T) {
	d := startLifecycleDaemon(t, "test")
	id, err := home.GetOrCreateServerID(d.home)
	if err != nil {
		t.Fatal(err)
	}
	pid := liveOtherProcess(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	lock := daemon.PIDLockInfo{PID: pid, ExeName: filepath.Base(exe), Listen: &d.addr, ServerID: id + "-other"}
	if err := daemon.WritePIDLock(d.home, lock); err != nil {
		t.Fatal(err)
	}
	if _, stopped, err := daemon.StopRunningWithTimeout(d.home, time.Second); err == nil || stopped {
		t.Fatalf("stopped=%v err=%v, want refusal for a different server", stopped, err)
	}
	owner, ok := daemon.ReadPIDLock(d.home)
	if !ok || owner.PID != pid || !daemon.ProcessAlive(pid) {
		t.Fatal("a mismatched listener must leave both the process and its lock alone")
	}
	owner.ServerID = id
	if err := daemon.UpdatePIDLock(d.home, owner, owner); err != nil {
		t.Fatal(err)
	}
	if _, stopped, err := daemon.StopRunningWithTimeout(d.home, time.Second); err != nil || !stopped {
		t.Fatalf("matching listener: stopped=%v err=%v", stopped, err)
	}
}

// `byspace restart` is a trigger. It asks the running daemon to restart, the daemon hands the ask
// to the process that owns it, and the command reports the successor that answers afterwards.
func TestRestartAsksTheDaemonAndReportsItsSuccessor(t *testing.T) {
	d := startLifecycleDaemon(t, "0.21.2")
	successor, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: d.home, Version: "0.21.3"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = successor.Close() })
	if err := d.record(liveOtherProcess(t)); err != nil {
		t.Fatal(err)
	}
	asked := d.playOwner(t, func(req server.ControlRequest) {
		if !req.Restart {
			return
		}
		d.serving.Store(http.HandlerFunc(successor.ServeHTTP))
		owner, ok := daemon.ReadPIDLock(d.home)
		if !ok {
			t.Error("lock disappeared before handoff")
			return
		}
		daemon.RemovePID(d.home, owner)
		if err := d.record(os.Getpid()); err != nil {
			t.Errorf("record the successor: %v", err)
		}
	})

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"restart"}, &out, &errOut); code != 0 {
		t.Fatalf("restart failed (code %d): %s", code, errOut.String())
	}

	req := <-asked
	if !req.Restart || req.Reason != "requested by byspace daemon restart" {
		t.Fatalf("the daemon handed its owner %+v, want the restart the command asked for", req)
	}
	if want := fmt.Sprintf("restarted  pid=%d  addr=%s", os.Getpid(), d.addr); !strings.Contains(out.String(), want) {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestDaemonReloadReportsHandEditedProviderConfigFailure(t *testing.T) {
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if err := store.New(d.home).SaveDaemonConfig(map[string]any{
		"providers": map[string]any{
			"reload-commandless-acp": map[string]any{"extends": "acp", "baseUrl": "http://127.0.0.1:1"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "reload"}, &out, &errOut); code == 0 {
		t.Fatalf("reload succeeded with an invalid provider config; stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "reload-commandless-acp") || !strings.Contains(errOut.String(), "command") {
		t.Fatalf("reload error = %q, want the provider and missing-command reason", errOut.String())
	}
}

func TestDaemonReloadReportsMalformedHandEditedProviders(t *testing.T) {
	for _, tc := range []struct {
		name      string
		providers any
		want      string
	}{
		{name: "wrong root type", providers: "broken", want: "providers"},
		{name: "wrong enabled type", providers: map[string]any{"bad": map[string]any{"extends": "pi", "enabled": "false"}}, want: "enabled"},
		{name: "invalid native launch config", providers: map[string]any{"work-pi": map[string]any{"extends": "pi", "command": 42}}, want: "command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := startLifecycleDaemon(t, "0.21.2")
			if err := d.record(os.Getpid()); err != nil {
				t.Fatal(err)
			}
			if err := store.New(d.home).SaveDaemonConfig(map[string]any{"providers": tc.providers}); err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			if code := Main("0.21.2", []string{"daemon", "reload"}, &out, &errOut); code == 0 {
				t.Fatalf("reload accepted malformed provider config; stdout=%q stderr=%q", out.String(), errOut.String())
			}
			if !strings.Contains(errOut.String(), tc.want) {
				t.Fatalf("reload error = %q, want %q", errOut.String(), tc.want)
			}
		})
	}
}

func TestDaemonReloadReportsMalformedChiefSelection(t *testing.T) {
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if err := store.New(d.home).SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": 42}}); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "reload"}, &out, &errOut); code == 0 || !strings.Contains(errOut.String(), "chief.provider:") || strings.Contains(errOut.String(), `""`) {
		t.Fatalf("reload malformed Chief selection: code=%d stderr=%q", code, errOut.String())
	}
}

func TestDaemonReloadReportsUnsupportedChiefProvider(t *testing.T) {
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if err := store.New(d.home).SaveDaemonConfig(map[string]any{
		"providers": map[string]any{
			"reload-chief-acp": map[string]any{"extends": "acp", "command": []any{"agent", "acp"}},
		},
		"chief": map[string]any{"provider": "reload-chief-acp"},
	}); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "reload"}, &out, &errOut); code == 0 {
		t.Fatalf("reload succeeded with an unsupported Chief provider; stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "reload-chief-acp") || !strings.Contains(errOut.String(), "not supported") || strings.Contains(errOut.String(), "existing Main Agent remains") {
		t.Fatalf("reload error = %q, want unsupported provider without claiming a nonexistent Main Agent", errOut.String())
	}
}

// `byspace daemon stop` is a trigger too: the daemon hands the ask to its process owner, and the
// command reports the daemon that stopped. It signals nothing itself while the daemon answers.
func TestDaemonStopAsksTheDaemonAndReportsItStopped(t *testing.T) {
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	asked := d.playOwner(t, func(req server.ControlRequest) {
		if req.Restart {
			return
		}
		d.serving.Store(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "stopped", http.StatusServiceUnavailable)
		}))
	})

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "stop"}, &out, &errOut); code != 0 {
		t.Fatalf("daemon stop failed (code %d): %s", code, errOut.String())
	}

	req := <-asked
	if req.Restart || req.Reason != "requested by byspace daemon stop" {
		t.Fatalf("the daemon handed its owner %+v, want the stop the command asked for", req)
	}
	if want := fmt.Sprintf("stopped  pid=%d  home=%s", os.Getpid(), d.home); !strings.Contains(out.String(), want) {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

// `byspace reload` is a trigger: it asks the daemon to re-read its configuration and renders the
// report the daemon answers with.
func TestReloadAsksTheDaemonAndRendersItsReport(t *testing.T) {
	unsetEnv(t, "BYSPACE_LISTEN")
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	// The listen address is read when the daemon starts; nothing picks it up while it runs.
	store.New(d.home).SaveDaemonConfig(map[string]any{"listen": "127.0.0.1:6799"})

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"reload"}, &out, &errOut); code != 0 {
		t.Fatalf("reload failed (code %d): %s", code, errOut.String())
	}

	for _, want := range []string{"restart required (1)", "  daemon.listen", "restart pending", "next idle moment"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want it to render %q", out.String(), want)
		}
	}
}
