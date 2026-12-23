package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

// `daemon status` with no --addr must find the daemon this home recorded.
//
// The probe used to run against the raw flag, which is empty when omitted, so it failed with an
// empty URL and printed "stopped" for every running daemon. The address that works is in the PID
// lock the daemon wrote — the same one the rest of the CLI dials.
func TestDaemonStatusProbesTheAddressTheDaemonRecorded(t *testing.T) {
	installCLIHealthExecutables(t)
	t.Setenv("BYSPACE_HOST", "")
	homeDir := t.TempDir()
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: filepath.Join(homeDir, "daemon"), Version: "9.9.9-test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv)
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), Listen: &addr}); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Main("9.9.9-test", []string{"daemon", "status", "--home", homeDir}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "running") || !strings.Contains(out.String(), srv.ServerID()) {
		t.Fatalf("output = %q, want the recorded daemon reported as running", out.String())
	}
}

// A home with no daemon must keep saying so instead of inventing one.
func TestDaemonStatusReportsStoppedWithoutADaemon(t *testing.T) {
	installCLIHealthExecutables(t)
	homeDir := t.TempDir()
	// An explicitly closed fixture address must not fall through to port 6777.
	host := httptest.NewServer(http.NotFoundHandler())
	host.Close()

	var out, errOut bytes.Buffer
	if code := Main("9.9.9-test", []string{"daemon", "status", "--home", homeDir, "--addr", host.URL}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "stopped") {
		t.Fatalf("output = %q, want stopped", out.String())
	}
}

// `daemon start` must listen where every other command looks.
//
// The dev port used to be the fallback, so a start with no flags bound 6778 while `daemon status`
// and `ls` fell through to 6777 and reported a stopped daemon that had just started.
func TestDefaultListenAddrUsesThePackagedPort(t *testing.T) {
	t.Setenv("BYSPACE_LISTEN", "")
	if got := defaultListenAddr(); got != DefaultTCPListen {
		t.Fatalf("defaultListenAddr() = %q, want %q", got, DefaultTCPListen)
	}

	candidates := daemonHostCandidates("")
	if len(candidates) == 0 || candidates[len(candidates)-1] != DefaultTCPListen {
		t.Fatalf("candidates = %v, want the packaged port last", candidates)
	}
}

// BYSPACE_LISTEN still wins: repository development sets it, and a service peer passes its port.
func TestDefaultListenAddrHonoursTheEnvironment(t *testing.T) {
	t.Setenv("BYSPACE_LISTEN", "0.0.0.0:9100")
	if got := defaultListenAddr(); got != "0.0.0.0:9100" {
		t.Fatalf("defaultListenAddr() = %q, want the env value", got)
	}
}

// The timeout message must describe this start, not the previous daemon's metrics.
func TestDaemonLogTailReadsOnlyWhatThisStartWrote(t *testing.T) {
	homeDir := t.TempDir()
	path := daemon.LogPath(homeDir)
	previous := `{"level":30,"msg":"ws_runtime_metrics","uptimeSeconds":13985}` + "\n"
	if err := os.WriteFile(path, []byte(previous), 0o600); err != nil {
		t.Fatal(err)
	}
	since := daemonLogSize(homeDir)

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(
		`{"level":30,"msg":"ws_runtime_metrics","uptimeSeconds":1}` + "\n" +
			"bind: address already in use\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()

	tail := daemonLogTail(homeDir, since)
	if !strings.Contains(tail, "address already in use") {
		t.Fatalf("tail = %q, want the failure line", tail)
	}
	if strings.Contains(tail, "13985") {
		t.Fatalf("tail = %q, want no lines from before this start", tail)
	}
	// Periodic metrics are noise in an error message even when this start wrote them.
	if strings.Contains(tail, "ws_runtime_metrics") {
		t.Fatalf("tail = %q, want the metrics lines filtered out", tail)
	}
}

// A start that writes nothing should say so rather than repeat older output.
func TestDaemonLogTailReportsAnEmptyStart(t *testing.T) {
	homeDir := t.TempDir()
	path := daemon.LogPath(homeDir)
	if err := os.WriteFile(path, []byte("old line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tail := daemonLogTail(homeDir, daemonLogSize(homeDir)); !strings.Contains(tail, "wrote nothing") {
		t.Fatalf("tail = %q, want the empty-start message", tail)
	}
}

// Without a recorded offset the whole log is still readable, minus the metrics.
func TestDaemonLogTailFallsBackToTheWholeLog(t *testing.T) {
	homeDir := t.TempDir()
	path := filepath.Join(homeDir, "daemon.log")
	if err := os.WriteFile(path, []byte("old line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tail := daemonLogTail(homeDir, 0); !strings.Contains(tail, "old line") {
		t.Fatalf("tail = %q, want the log contents", tail)
	}
}

// A second `daemon start` from the same home must say the daemon is already up, even when the
// address in the flags differs from the one it is bound to.
//
// It used to probe only the flagged address, so a start that disagreed with the running daemon
// spawned a second process for the same home, which lost the bind race and reported a timeout.
func TestDaemonStartReportsADaemonAlreadyOwnsTheHome(t *testing.T) {
	homeDir := t.TempDir()
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: filepath.Join(homeDir, "daemon"), Version: "9.9.9-test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ts := httptest.NewServer(srv)
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), Listen: &addr}); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	code := Main("9.9.9-test",
		[]string{"daemon", "start", "--home", homeDir, "--addr", "127.0.0.1:1"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("daemon start failed (%d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "already running") || !strings.Contains(out.String(), srv.ServerID()) {
		t.Fatalf("output = %q, want the running daemon reported", out.String())
	}
	if !strings.Contains(out.String(), "127.0.0.1:1") {
		t.Fatalf("output = %q, want the mismatched address mentioned", out.String())
	}
	if !strings.Contains(out.String(), fmt.Sprintf("pid=%d", os.Getpid())) {
		t.Fatalf("output = %q, want the running daemon's pid", out.String())
	}
}

// An older daemon already on the default port must not be reported as this home's daemon.
//
// The Node daemon answers /api/health without a serverId. Counting that as "running" sent the user
// to a daemon that cannot speak this protocol at all, and made a start fail somewhere further down.
func TestDaemonStatusIgnoresADaemonFromAnotherBuild(t *testing.T) {
	installCLIHealthExecutables(t)
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer legacy.Close()
	port := strings.TrimPrefix(legacy.URL, "http://")

	homeDir := t.TempDir()
	var out, errOut bytes.Buffer
	if code := Main("9.9.9-test",
		[]string{"daemon", "status", "--home", homeDir, "--addr", port}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (%d): %s", code, errOut.String())
	}
	// An explicit --addr may name it, but the output has to say what it is.
	if strings.Contains(out.String(), "running") &&
		!strings.Contains(out.String(), "not this build") {
		t.Fatalf("output = %q, want the older daemon called out", out.String())
	}

	var startOut, startErr bytes.Buffer
	if code := Main("9.9.9-test",
		[]string{"daemon", "start", "--home", homeDir, "--addr", port},
		&startOut, &startErr); code == 0 {
		t.Fatalf("daemon start reported success against a foreign daemon: %q", startOut.String())
	}
}

// A daemon serving a home binds the saved daemon.listen unless the flag or environment owns the
// address. This is what makes the settings page's LAN toggle take effect on the next start.
func TestResolveServeListenAddr(t *testing.T) {
	t.Setenv("BYSPACE_LISTEN", "")
	homeDir := t.TempDir()
	if got := resolveServeListenAddr("", homeDir); got != DefaultTCPListen {
		t.Fatalf("fresh home = %q, want %q", got, DefaultTCPListen)
	}
	store.New(homeDir).SaveDaemonConfig(map[string]any{"listen": "0.0.0.0:9100"})
	if got := resolveServeListenAddr("", homeDir); got != "0.0.0.0:9100" {
		t.Fatalf("saved home = %q, want the saved address", got)
	}
	if got := resolveServeListenAddr("127.0.0.1:9200", homeDir); got != "127.0.0.1:9200" {
		t.Fatalf("explicit flag = %q, want the flag to win", got)
	}
	t.Setenv("BYSPACE_LISTEN", "127.0.0.1:9300")
	if got := resolveServeListenAddr("", homeDir); got != "127.0.0.1:9300" {
		t.Fatalf("environment = %q, want BYSPACE_LISTEN to win", got)
	}
}
