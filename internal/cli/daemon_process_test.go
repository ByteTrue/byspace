package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
	"github.com/ByteTrue/byspace/internal/webui"
)

// The start verbs, the second-instance behaviour and the always-served interface, driven through
// the one seam every door shares: Main(version, args, &out, &errOut).

// freeLoopbackAddr returns a loopback address nothing is listening on.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// isolatedDaemonHome prepares a home nothing outside the test can reach: process start writes to
// the user's agent and skill homes, so those are pointed at the temp home too, and the daemon's
// own update cadence is turned off so it never reaches the release feed.
func isolatedDaemonHome(t *testing.T) string {
	t.Helper()
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("BYSPACE_HOME", homeDir)
	t.Setenv("BYSPACE_LISTEN", "")
	t.Setenv("BYSPACE_HOST", "")
	t.Setenv("BYSPACE_RELAY_ENDPOINT", "")
	t.Setenv("BYSPACE_RELAY_USE_TLS", "")
	// No tray: the daemon must not put an icon on the machine that runs the suite.
	t.Setenv("BYSPACE_HEADLESS_TRAY", "1")
	t.Setenv("BYSPACE_E2E", "1")
	t.Setenv("BYSPACE_NO_INSTALL", "1")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	store.New(homeDir).SaveDaemonConfig(map[string]any{
		"update": map[string]any{"autoCheck": false, "idleAutoRestart": false},
	})
	return homeDir
}

// waitForHealth blocks until the daemon answers /health on addr.
func waitForHealth(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := (&http.Client{Timeout: time.Second}).Get("http://" + addr + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("the daemon never answered /health on %s", addr)
}

// askTheDaemonToStop plays a client: it asks the running daemon to stop, which is the control
// request the process that owns the daemon answers by shutting down.
func askTheDaemonToStop(t *testing.T, addr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWSAt(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := sendSessionReq(ctx, ws, map[string]any{
		"type":      "daemon.shutdown.request",
		"requestId": "test_stop",
		"reason":    "the test is done",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := waitSessionResp(ctx, ws, "daemon.shutdown.response", "shutdown_requested"); err != nil {
		t.Fatal(err)
	}
}

// startTheDaemon runs the root command the way a launch does and returns the channel its exit
// code arrives on.
func startTheDaemon(t *testing.T, homeDir, addr string, out, errOut *bytes.Buffer) <-chan int {
	t.Helper()
	t.Setenv("PI_COMMAND", providerfixture.Configure(t, homeDir, ""))
	exited := make(chan int, 1)
	go func() {
		exited <- Main("9.9.9-test", []string{"--home", homeDir, "--addr", addr}, out, errOut)
	}()
	waitForHealth(t, addr)
	return exited
}

// awaitExit reads the daemon's exit code and reports it.
func awaitExit(t *testing.T, exited <-chan int, errOut *bytes.Buffer) {
	t.Helper()
	select {
	case code := <-exited:
		if code != 0 {
			t.Fatalf("the daemon exited with %d: %s", code, errOut.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the daemon never stopped after the control request")
	}
}

// When a successor reclaims the home, the former daemon must stop serving and
// its deferred cleanup must not delete the successor's lock.
func TestDaemonStopsWhenItsPIDLockIsReplaced(t *testing.T) {
	homeDir := isolatedDaemonHome(t)
	t.Setenv("PI_COMMAND", providerfixture.Configure(t, homeDir, ""))
	addr := freeLoopbackAddr(t)
	ticks := make(chan time.Time, 1)
	exited := make(chan error, 1)
	go func() {
		exited <- runDaemonProcess("test", []string{"--home", homeDir, "--addr", addr}, io.Discard, io.Discard, ticks)
	}()
	waitForHealth(t, addr)
	owner, ok := daemon.ReadPIDLock(homeDir)
	if !ok {
		t.Fatal("missing lock after startup")
	}
	daemon.RemovePID(homeDir, owner)
	next, err := daemon.AcquirePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), StartedAt: "next"})
	if err != nil {
		t.Fatal(err)
	}
	ticks <- time.Now()
	select {
	case err := <-exited:
		if !errors.Is(err, daemon.ErrPIDLockHeld) {
			t.Fatalf("unexpected exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		askTheDaemonToStop(t, addr)
		<-exited
		t.Fatal("the former owner continued serving after losing the lock")
	}
	if got, ok := daemon.ReadPIDLock(homeDir); !ok || got.StartedAt != next.StartedAt {
		t.Fatalf("former owner removed the next lock: %+v", got)
	}
	if _, err := probeHealth(addr); err == nil {
		t.Fatal("the former owner still answers on the listener")
	}
}

// Running the executable is the daemon: the root command serves this home's daemon in this
// process, and it opens nothing.
func TestTheExecutableIsTheDaemonAndOpensNothing(t *testing.T) {
	homeDir := isolatedDaemonHome(t)
	addr := freeLoopbackAddr(t)

	var out, errOut bytes.Buffer
	exited := startTheDaemon(t, homeDir, addr, &out, &errOut)

	askTheDaemonToStop(t, addr)
	awaitExit(t, exited, &errOut)

	if !strings.Contains(out.String(), "listening on "+addr) {
		t.Fatalf("output = %q, want the listening line", out.String())
	}
	// Starting never opens the interface: no door of the start path hands a URL to a browser.
	if strings.Contains(out.String(), "http://") || strings.Contains(errOut.String(), "http://") {
		t.Fatalf("starting opened the interface: stdout=%q stderr=%q", out.String(), errOut.String())
	}
}

// The interface is part of the daemon: whatever a build embeds is what it serves. A plain
// `go test` binary embeds none — the bundle is exported into it by the daemon-web-ui build —
// so this is the one test the go-tests job runs again after exporting the bundle.
func TestTheDaemonServesTheInterfaceItEmbeds(t *testing.T) {
	if webui.NewHandler("") == nil {
		t.Skip("this build embeds no web interface; the go-tests job runs this after exporting the bundle")
	}
	homeDir := isolatedDaemonHome(t)
	addr := freeLoopbackAddr(t)

	var out, errOut bytes.Buffer
	exited := startTheDaemon(t, homeDir, addr, &out, &errOut)

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://" + addr + "/")
	if err != nil {
		t.Fatalf("GET / : %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / = %d, want 200: the daemon always serves its own interface", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / content type = %q, want the web interface", resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(strings.ToLower(string(body)), "<html") {
		t.Fatalf("GET / body = %q, want the embedded index document", string(body))
	}

	askTheDaemonToStop(t, addr)
	awaitExit(t, exited, &errOut)
}

// The headless server command and the app, gui and tray commands are gone.
func TestTheRemovedStartVerbsAreUnknown(t *testing.T) {
	isolatedDaemonHome(t)
	for _, verb := range []string{"serve", "app", "gui", "tray"} {
		var out, errOut bytes.Buffer
		if code := Main("9.9.9-test", []string{verb}, &out, &errOut); code == 0 {
			t.Fatalf("%q still starts something: %q", verb, out.String())
		}
		if !strings.Contains(errOut.String(), "unknown command") {
			t.Fatalf("%q: stderr = %q, want it reported as an unknown command", verb, errOut.String())
		}
	}
}

// The flags that turned the daemon into half a deployment are gone with them.
func TestTheDaemonNoLongerTakesAWebInterfaceSwitch(t *testing.T) {
	homeDir := isolatedDaemonHome(t)
	for _, flag := range []string{"--no-web-ui", "--web-ui", "--web-dir", "--foreground"} {
		var out, errOut bytes.Buffer
		code := Main("9.9.9-test", []string{"--home", homeDir, "--addr", freeLoopbackAddr(t), flag}, &out, &errOut)
		if code == 0 {
			t.Fatalf("%s was accepted: %q", flag, out.String())
		}
	}
}

// A second launch for the same home reports the daemon that owns it and exits: it neither
// attaches to it nor takes it over.
func TestASecondInstanceReportsTheRunningDaemon(t *testing.T) {
	homeDir := isolatedDaemonHome(t)
	running := liveOtherProcess(t)
	recorded := "127.0.0.1:65533"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: running, ExeName: filepath.Base(exe), Listen: &recorded}); err != nil {
		t.Fatal(err)
	}

	addr := freeLoopbackAddr(t)
	var out, errOut bytes.Buffer
	if code := Main("9.9.9-test", []string{"--home", homeDir, "--addr", addr}, &out, &errOut); code != 0 {
		t.Fatalf("the second instance failed (%d): %s", code, errOut.String())
	}
	want := fmt.Sprintf("already running  pid=%d  addr=%s", running, recorded)
	if !strings.Contains(out.String(), want) {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
	// Nothing was bound: the address it was asked for is still free.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the second instance bound %s: %v", addr, err)
	}
	_ = ln.Close()
	// The lock the running daemon owns is untouched.
	lock, ok := daemon.ReadPIDLock(homeDir)
	if !ok || lock.PID != running {
		t.Fatalf("pid lock = %+v, want the running daemon's", lock)
	}
}

// Another home's daemon is not this home's: separate homes and ports stay independent.
func TestASeparateHomeStartsItsOwnDaemon(t *testing.T) {
	other := isolatedDaemonHome(t)
	running := liveOtherProcess(t)
	recorded := "127.0.0.1:65532"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := daemon.WritePIDLock(other, daemon.PIDLockInfo{PID: running, ExeName: filepath.Base(exe), Listen: &recorded}); err != nil {
		t.Fatal(err)
	}

	homeDir := t.TempDir()
	t.Setenv("BYSPACE_HOME", homeDir)
	store.New(homeDir).SaveDaemonConfig(map[string]any{
		"update": map[string]any{"autoCheck": false, "idleAutoRestart": false},
	})
	addr := freeLoopbackAddr(t)

	var out, errOut bytes.Buffer
	exited := startTheDaemon(t, homeDir, addr, &out, &errOut)
	askTheDaemonToStop(t, addr)
	awaitExit(t, exited, &errOut)

	if !strings.Contains(out.String(), "listening on "+addr) {
		t.Fatalf("output = %q, want this home's own daemon", out.String())
	}
}

// byspace web opens the interface of the daemon that is already running. It is a small action,
// not a second way to start one.
func TestWebOpensTheRunningDaemonAndStartsNothing(t *testing.T) {
	unsetEnv(t, "BYSPACE_LISTEN")
	t.Setenv("BYSPACE_E2E", "1")
	d := startLifecycleDaemon(t, "0.21.2")
	if err := d.record(os.Getpid()); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"web"}, &out, &errOut); code != 0 {
		t.Fatalf("web failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "http://"+d.addr+"/") {
		t.Fatalf("output = %q, want the running daemon's interface", out.String())
	}
}

// daemon start makes sure the daemon is running and reports the one that already owns the home.
func TestDaemonStartReportsTheDaemonThatOwnsTheHome(t *testing.T) {
	unsetEnv(t, "BYSPACE_LISTEN")
	t.Setenv("BYSPACE_E2E", "1")
	d := startLifecycleDaemon(t, "0.21.2")
	running := liveOtherProcess(t)
	if err := d.record(running); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "start", "--home", d.home, "--addr", "127.0.0.1:1"}, &out, &errOut); code != 0 {
		t.Fatalf("daemon start failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "already running") || !strings.Contains(out.String(), d.addr) {
		t.Fatalf("output = %q, want the running daemon reported with its address", out.String())
	}
	if !strings.Contains(out.String(), fmt.Sprintf("pid=%d", running)) {
		t.Fatalf("output = %q, want the running daemon's pid", out.String())
	}
}

// daemon start no longer takes the flags that made it a different kind of process.
func TestDaemonStartRejectsTheRemovedFlags(t *testing.T) {
	unsetEnv(t, "BYSPACE_LISTEN")
	t.Setenv("BYSPACE_E2E", "1")
	homeDir := t.TempDir()
	for _, flag := range []string{"--foreground", "--no-web-ui", "--web-ui"} {
		var out, errOut bytes.Buffer
		if code := Main("9.9.9-test", []string{"daemon", "start", "--home", homeDir, flag}, &out, &errOut); code == 0 {
			t.Fatalf("%s was accepted: %q", flag, out.String())
		}
	}
}

// The service definition registers the same thing the executable is: no headless server command.
func TestTheServiceDefinitionRunsTheExecutableItself(t *testing.T) {
	unit := daemon.RenderSystemdUnit("/usr/local/bin/byspace", []string{"--home", "/home/u/.byspace"}, nil)
	if strings.Contains(unit, "serve") {
		t.Fatalf("unit = %q, want no headless server command", unit)
	}
	if !strings.Contains(unit, "--home") {
		t.Fatalf("unit = %q, want the home forwarded", unit)
	}
	plist := daemon.RenderLaunchdPlist("/usr/local/bin/byspace", []string{"--home", "/home/u/.byspace"}, nil, "")
	if strings.Contains(plist, "<string>serve</string>") {
		t.Fatalf("plist = %q, want no headless server command", plist)
	}
}

func TestDaemonPublishesOwnerIPCAndCleansItUp(t *testing.T) {
	homeDir := isolatedDaemonHome(t)
	t.Setenv("BYSPACE_PASSWORD", "")
	addr := freeLoopbackAddr(t)

	var out, errOut bytes.Buffer
	exited := startTheDaemon(t, homeDir, addr, &out, &errOut)

	lock, ok := daemon.ReadPIDLock(homeDir)
	if !ok || strings.TrimSpace(lock.OwnerEndpoint) == "" || lock.ServerID == "" {
		t.Fatalf("pid lock = %+v (ok=%v), want a published owner endpoint and server id", lock, ok)
	}
	if _, err := os.Stat(lock.OwnerEndpoint); err != nil {
		t.Fatalf("owner endpoint %s was not created: %v", lock.OwnerEndpoint, err)
	}

	askTheDaemonToStop(t, addr)
	awaitExit(t, exited, &errOut)

	if _, err := os.Stat(lock.OwnerEndpoint); !os.IsNotExist(err) {
		t.Fatalf("owner endpoint %s survived shutdown: %v", lock.OwnerEndpoint, err)
	}
	if _, ok := daemon.ReadPIDLock(homeDir); ok {
		t.Fatal("pid lock survived shutdown")
	}
}
