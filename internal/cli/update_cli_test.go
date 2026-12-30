package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

// updateFeed is a release host: it answers the lookup with one release and serves that release's
// payload, the way the real release host does.
type updateFeed struct {
	version  string
	served   []byte
	checksum string
	lookups  atomic.Int64
}

func startUpdateFeed(t *testing.T, version string, payload []byte) *updateFeed {
	t.Helper()
	sum := sha256.Sum256(payload)
	feed := &updateFeed{version: version, served: payload, checksum: hex.EncodeToString(sum[:])}
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feed" {
			feed.lookups.Add(1)
			_ = json.NewEncoder(w).Encode(selfupdate.Release{
				Version: feed.version,
				URL:     "https://example.invalid/releases/" + feed.version,
				Assets: map[string]selfupdate.Asset{
					selfupdate.BinaryAsset(): {
						URL:    "http://" + r.Host + "/download",
						Size:   int64(len(feed.served)),
						SHA256: feed.checksum,
					},
				},
			})
			return
		}
		_, _ = w.Write(feed.served)
	}))
	t.Cleanup(host.Close)
	t.Setenv("BYSPACE_UPDATE_FEED", host.URL+"/feed")
	return feed
}

// daemonHome makes a home directory whose removal tolerates a daemon that is still finishing
// a write: a provider probe that completes after Close persists its cache, and a removal that
// races with it fails on Windows.
func daemonHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "byspace-update-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for attempt := 0; attempt < 40; attempt++ {
			if err := os.RemoveAll(dir); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	return dir
}

// updateDaemon is an isolated in-process daemon the CLI finds the way it finds a real one: through
// the pid lock its home recorded. It installs into a file of its own, never into the test binary.
type updateDaemon struct {
	addr       string
	home       string
	executable string
}

// startUpdateDaemon starts a daemon that keeps serving the version it was built with.
func startUpdateDaemon(t *testing.T, version string) *updateDaemon {
	t.Helper()
	return startUpdateDaemonWithSuccessor(t, version, "", nil)
}

// startRestartingUpdateDaemon starts a daemon whose address answers on newVersion once the install
// has landed in its executable, the way a daemon that restarted into the update does. A daemon
// cannot replace its own process from inside a test, so the successor is a second daemon that
// takes over the address at the moment the install lands.
func startRestartingUpdateDaemon(t *testing.T, version, newVersion string, payload []byte) *updateDaemon {
	t.Helper()
	return startUpdateDaemonWithSuccessor(t, version, newVersion, payload)
}

func startUpdateDaemonWithSuccessor(t *testing.T, version, successorVersion string, payload []byte) *updateDaemon {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_HOST", "")
	homeDir := daemonHome(t)
	t.Setenv("BYSPACE_HOME", homeDir)
	executable := filepath.Join(t.TempDir(), updatefixture.ExecutableName())
	predecessor := []byte("old-binary")
	if selfupdate.Released(version) {
		predecessor = updatefixture.BySpaceBinary(t, version)
	}
	if err := os.WriteFile(executable, predecessor, 0o755); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: homeDir, Version: version, UpdateExecutable: executable}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	var serving atomic.Value
	serving.Store(http.Handler(srv))
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serving.Load().(http.Handler).ServeHTTP(w, r)
	}))
	t.Cleanup(host.Close)
	if successorVersion != "" {
		successor, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: homeDir, Version: successorVersion, UpdateExecutable: executable}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = successor.Close() })
		go func() {
			deadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(deadline) {
				if body, readErr := os.ReadFile(executable); readErr == nil && bytes.Equal(body, payload) {
					serving.Store(http.Handler(successor))
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	addr := strings.TrimPrefix(host.URL, "http://")
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), Listen: &addr}); err != nil {
		t.Fatal(err)
	}
	return &updateDaemon{addr: addr, home: homeDir, executable: executable}
}

func (d *updateDaemon) executableBytes(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile(d.executable)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func (d *updateDaemon) executableContents(t *testing.T) string {
	t.Helper()
	return string(d.executableBytes(t))
}

// waitForRestartWithin shortens how long the command waits for the daemon to come back on the
// version it installed, so a test that asserts "still waiting" does not sit out the real window.
func waitForRestartWithin(t *testing.T, d time.Duration) {
	t.Helper()
	previous := updateRestartWait
	updateRestartWait = d
	t.Cleanup(func() { updateRestartWait = previous })
}

// installTargetOfThisProcess points the in-process core at a disposable executable of its own,
// so an install in a test never replaces the binary the test is running from.
func installTargetOfThisProcess(t *testing.T, initial []byte) string {
	t.Helper()
	executable := filepath.Join(t.TempDir(), updatefixture.ExecutableName())
	if err := os.WriteFile(executable, initial, 0o755); err != nil {
		t.Fatal(err)
	}
	previous := updateExecutable
	updateExecutable = func() (string, error) { return executable, nil }
	t.Cleanup(func() { updateExecutable = previous })
	return executable
}

// A check asks the running daemon and stays read-only: it reports what the daemon found and
// installs nothing.
func TestUpdateCheckAsksTheDaemonAndInstallsNothing(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.21.2")
	feed := startUpdateFeed(t, "0.25.0", updatefixture.BySpaceBinary(t, "0.25.0"))
	d := startUpdateDaemon(t, "0.21.2")

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"update", "check"}, &out, &errOut); code != 0 {
		t.Fatalf("update check failed (code %d): %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "checking for a newer byspace") {
		t.Fatalf("the command did not say what it was doing before the lookup: %q", out.String())
	}
	if !strings.Contains(out.String(), "byspace 0.25.0 is available (the daemon at "+d.addr+" runs 0.21.2)") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	if !strings.Contains(out.String(), "run `byspace update` to install it") {
		t.Fatalf("check mode did not say how to install: %q", out.String())
	}
	if !bytes.Equal(d.executableBytes(t), predecessor) {
		t.Fatalf("a check replaced the executable")
	}
	if got := feed.lookups.Load(); got != 1 {
		t.Fatalf("the daemon looked the release up %d times, want 1", got)
	}
}

// An install asks the daemon to do the work, says what it is doing while the daemon does it, and
// reports that the new executable is in place and waiting for an idle moment.
func TestUpdateInstallsThroughTheDaemonAndSaysItIsWaitingForAnIdleMoment(t *testing.T) {
	payload := updatefixture.BySpaceBinary(t, "0.25.0")
	startUpdateFeed(t, "0.25.0", payload)
	d := startUpdateDaemon(t, "0.21.2")
	waitForRestartWithin(t, 200*time.Millisecond)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"update"}, &out, &errOut); code != 0 {
		t.Fatalf("update failed (code %d): %s", code, errOut.String())
	}
	text := out.String()
	if !strings.HasPrefix(text, "checking for a newer byspace (the daemon at "+d.addr+" runs 0.21.2)") {
		t.Fatalf("the command did not say what it was doing before the lookup: %q", text)
	}
	if want := fmt.Sprintf("  downloading 0 B / %s (0%%)", humanBytes(int64(len(payload)))); !strings.Contains(text, want) {
		t.Fatalf("no byte progress was rendered, want %q in %q", want, text)
	}
	if !strings.Contains(text, "  installing …") {
		t.Fatalf("no installing phase was rendered: %q", text)
	}
	if !strings.Contains(text, "✓ installed byspace 0.25.0 · waiting for an idle moment to restart") {
		t.Fatalf("unexpected result: %q", text)
	}
	if !bytes.Equal(d.executableBytes(t), payload) {
		t.Fatalf("the executable bytes differed from the verified release payload")
	}
	updatefixture.AssertInstalledProductAndVersion(t, d.executable, "0.25.0")
}

// A daemon that relaunched into the update is reported as restarted, not as waiting.
func TestUpdateReportsADaemonThatRestartedIntoTheUpdate(t *testing.T) {
	payload := updatefixture.BySpaceBinary(t, "0.25.0")
	startUpdateFeed(t, "0.25.0", payload)
	startRestartingUpdateDaemon(t, "0.21.2", "0.25.0", payload)
	waitForRestartWithin(t, 10*time.Second)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"update"}, &out, &errOut); code != 0 {
		t.Fatalf("update failed (code %d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "✓ installed byspace 0.25.0 and restarted the daemon into it") {
		t.Fatalf("unexpected result: %q", out.String())
	}
	if strings.Contains(out.String(), "waiting for an idle moment") {
		t.Fatalf("a restarted daemon was reported as waiting: %q", out.String())
	}
}

// Only the daemon's executable is updated. When this CLI runs from another file, the command says
// so and prints both paths and both versions.
func TestUpdateSaysWhenTheCLIIsNotTheDaemonsExecutable(t *testing.T) {
	startUpdateFeed(t, "0.25.0", updatefixture.BySpaceBinary(t, "0.25.0"))
	d := startUpdateDaemon(t, "0.21.2")
	cliPath, err := selfupdate.Executable()
	if err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Main("0.21.1", []string{"update", "check"}, &out, &errOut); code != 0 {
		t.Fatalf("update check failed (code %d): %s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "this CLI is not the executable the daemon runs") {
		t.Fatalf("the command did not say the executables differ: %q", text)
	}
	if !strings.Contains(text, "this CLI    "+cliPath+" (0.21.1)") {
		t.Fatalf("the CLI's own path and version are missing: %q", text)
	}
	if !strings.Contains(text, "the daemon  "+d.executable+" (0.21.2)") {
		t.Fatalf("the daemon's path and version are missing: %q", text)
	}
}

// With no daemon running, the CLI process runs the same core itself: it installs the legitimate
// newer executable over its target and verifies the installed product and version agree with
// reported state, with nothing to restart.
func TestUpdateWithNoDaemonRunsTheCoreInThisProcess(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.21.2")
	payload := updatefixture.BySpaceBinary(t, "0.25.0")
	feed := startUpdateFeed(t, "0.25.0", payload)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_HOST", "")
	t.Setenv("BYSPACE_HOME", t.TempDir())
	executable := installTargetOfThisProcess(t, predecessor)
	updatefixture.AssertInstalledProductAndVersion(t, executable, "0.21.2")

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"update"}, &out, &errOut); code != 0 {
		t.Fatalf("update failed (code %d): %s", code, errOut.String())
	}
	text := out.String()
	if !strings.HasPrefix(text, "checking for a newer byspace (you have 0.21.2)") {
		t.Fatalf("the command did not say what it was doing before the lookup: %q", text)
	}
	if !strings.Contains(text, "✓ installed byspace 0.25.0 · nothing is running, so there is nothing to restart") {
		t.Fatalf("unexpected result: %q", text)
	}
	body, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, payload) {
		t.Fatalf("the executable bytes differed from the verified release payload")
	}
	updatefixture.AssertInstalledProductAndVersion(t, executable, "0.25.0")
	if got := feed.lookups.Load(); got != 1 {
		t.Fatalf("the core looked the release up %d times, want 1", got)
	}
}

// The read-only subcommand stays read-only when this process runs the core itself.
func TestUpdateCheckWithNoDaemonInstallsNothing(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.21.2")
	feed := startUpdateFeed(t, "0.25.0", updatefixture.BySpaceBinary(t, "0.25.0"))
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_HOST", "")
	t.Setenv("BYSPACE_HOME", t.TempDir())
	executable := installTargetOfThisProcess(t, predecessor)

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"update", "check"}, &out, &errOut); code != 0 {
		t.Fatalf("update check failed (code %d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "byspace 0.25.0 is available (you have 0.21.2) · run `byspace update` to install it") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	body, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, predecessor) {
		t.Fatalf("a check replaced the executable")
	}
	updatefixture.AssertInstalledProductAndVersion(t, executable, "0.21.2")
	if got := feed.lookups.Load(); got != 1 {
		t.Fatalf("the core looked the release up %d times, want 1", got)
	}
}

func TestUpdateWithNoDaemonRejectsWrongVersionPlainTextChecksumMismatchAndDowngrade(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")

	cases := []struct {
		name        string
		feedVersion string
		payload     []byte
		tamperBody  []byte
		wantCode    int
		wantErr     string
		wantOut     string
	}{
		{
			name:        "wrong version binary with matching checksum",
			feedVersion: "0.38.2",
			payload:     predecessor,
			wantCode:    1,
			wantErr:     `reports version "0.38.1", want "0.38.2"`,
		},
		{
			name:        "16 plain-text bytes with matching checksum",
			feedVersion: "0.38.2",
			payload:     []byte("not-a-real-bin!\n"),
			wantCode:    1,
			wantErr:     "not a valid",
		},
		{
			name:        "checksum mismatch",
			feedVersion: "0.38.2",
			payload:     predecessor,
			tamperBody:  []byte("corrupted-download"),
			wantCode:    1,
			wantErr:     "SHA-256 mismatch",
		},
		{
			name:        "downgrade refused",
			feedVersion: "0.38.0",
			payload:     predecessor,
			wantCode:    0,
			wantOut:     "already up to date",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			feed := startUpdateFeed(t, tc.feedVersion, tc.payload)
			if tc.tamperBody != nil {
				feed.served = tc.tamperBody
			}
			t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
			t.Setenv("BYSPACE_HOST", "")
			t.Setenv("BYSPACE_HOME", t.TempDir())
			executable := installTargetOfThisProcess(t, predecessor)

			var out, errOut bytes.Buffer
			code := Main("0.38.1", []string{"update"}, &out, &errOut)
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", code, tc.wantCode, out.String(), errOut.String())
			}
			if strings.Contains(out.String(), "✓ installed") {
				t.Fatalf("false success printed: %q", out.String())
			}
			if tc.wantErr != "" && !strings.Contains(errOut.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want %q", errOut.String(), tc.wantErr)
			}
			if tc.wantOut != "" && !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout = %q, want %q", out.String(), tc.wantOut)
			}
			body, err := os.ReadFile(executable)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(body, predecessor) {
				t.Fatalf("predecessor executable was modified on %s", tc.name)
			}
			updatefixture.AssertInstalledProductAndVersion(t, executable, "0.38.1")
		})
	}
}

// `daemon status` reports the daemon's update state and the preferences it acts on.
func TestDaemonStatusShowsTheUpdateStateAndPreferences(t *testing.T) {
	installCLIHealthExecutables(t)
	startUpdateFeed(t, "0.25.0", []byte("new-binary"))
	d := startUpdateDaemon(t, "0.21.2")
	store.New(d.home).SaveDaemonConfig(map[string]any{
		"update": map[string]any{"autoDownload": false, "checkIntervalMinutes": 30},
	})

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "status"}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (code %d): %s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"update:",
		"current version  0.21.2",
		"installed        none",
		"pending restart  no",
		"preferences      auto-check on · auto-download off · idle auto-restart on · check every 30 minutes",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("daemon status is missing %q: %q", want, text)
		}
	}
}

// A principal that cannot read update state still gets its daemon status sections; the update
// section says why it is unavailable instead of waiting out a timeout.
func TestReportUpdateStatusDegradesWhenDenied(t *testing.T) {
	mock := startDeniedPermissionMockChiefDaemon(t)
	t.Setenv("BYSPACE_HOME", t.TempDir())
	var out bytes.Buffer
	reportUpdateStatus(&out, mock.addr)
	text := out.String()
	if !strings.Contains(text, "update: unavailable") || !strings.Contains(text, "Permission denied for daemon.update.get_state.request") {
		t.Fatalf("reportUpdateStatus output = %q, want unavailable with the permission denial", text)
	}
}

// A full daemon status with an agent credential reports the allowed sections and explains the
// denied update read instead of timing out.
func TestDaemonStatusFromAgentCredentialDegradesWithoutUpdateState(t *testing.T) {
	installCLIHealthExecutables(t)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_HOST", "")
	homeDir := daemonHome(t)
	t.Setenv("BYSPACE_HOME", homeDir)
	agentID := "agt_status_denied"
	credential := "agent-status-test-credential"
	if err := store.New(homeDir).UpsertAgent(store.AgentRecord{ID: agentID, Cwd: t.TempDir(), Provider: "mock"}); err != nil {
		t.Fatal(err)
	}
	credentialDir := filepath.Join(homeDir, "agent-credentials")
	if err := os.MkdirAll(credentialDir, 0o700); err != nil {
		t.Fatal(err)
	}
	credentialFile := filepath.Join(credentialDir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(agentID))))
	credentialHash := sha256.Sum256([]byte(credential))
	raw, err := json.Marshal(map[string]string{"agentId": agentID, "tokenHash": hex.EncodeToString(credentialHash[:])})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credentialFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: homeDir, Version: "0.37.0"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	addr := strings.TrimPrefix(host.URL, "http://")
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), Listen: &addr}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_AGENT_ID", agentID)
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", credential)

	var out, errOut bytes.Buffer
	if code := Main("0.37.0", []string{"daemon", "status"}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (code %d): %s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "running  addr="+addr) {
		t.Fatalf("daemon status missing running line: %q", text)
	}
	if !strings.Contains(text, "update: unavailable (Permission denied for daemon.update.get_state.request)") {
		t.Fatalf("daemon status did not surface the denied update read: %q", text)
	}
	if strings.Contains(text, "context deadline exceeded") {
		t.Fatalf("daemon status waited for a timeout instead of reporting denial: %q", text)
	}
	if !strings.Contains(text, "providers:") || !strings.Contains(text, "relay") {
		t.Fatalf("daemon status omitted allowed sections: %q", text)
	}
}

// An installed update that waits for an idle moment is what the status section is for: it says why
// the daemon still reports the old version.
func TestDaemonStatusShowsAnInstalledUpdateWaitingForAnIdleMoment(t *testing.T) {
	installCLIHealthExecutables(t)
	payload := updatefixture.BySpaceBinary(t, "0.25.0")
	startUpdateFeed(t, "0.25.0", payload)
	startUpdateDaemon(t, "0.21.2")
	waitForRestartWithin(t, 100*time.Millisecond)

	var updateOut, updateErr bytes.Buffer
	if code := Main("0.21.2", []string{"update"}, &updateOut, &updateErr); code != 0 {
		t.Fatalf("update failed (code %d): %s", code, updateErr.String())
	}

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"daemon", "status"}, &out, &errOut); code != 0 {
		t.Fatalf("daemon status failed (code %d): %s", code, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"current version  0.21.2",
		"installed        0.25.0 · waiting for an idle moment",
		"pending restart  yes",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("daemon status is missing %q: %q", want, text)
		}
	}
}

func TestUpdateThroughDaemonRejectsInvalidPayloadsAndSurfacesStatusError(t *testing.T) {
	installCLIHealthExecutables(t)
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")

	for _, tc := range []struct {
		name    string
		payload []byte
		wantErr string
	}{
		{"wrong version binary", predecessor, `reports version "0.38.1", want "0.38.2"`},
		{"16 plain-text bytes", []byte("not-a-real-bin!\n"), "not a valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startUpdateFeed(t, "0.38.2", tc.payload)
			d := startUpdateDaemon(t, "0.38.1")

			var out, errOut bytes.Buffer
			if code := Main("0.38.1", []string{"update"}, &out, &errOut); code == 0 {
				t.Fatalf("update reported success on %s: %q", tc.name, out.String())
			}
			if strings.Contains(out.String(), "✓ installed") {
				t.Fatalf("false success printed: %q", out.String())
			}
			if !strings.Contains(errOut.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want %q", errOut.String(), tc.wantErr)
			}
			if !bytes.Equal(d.executableBytes(t), predecessor) {
				t.Fatalf("daemon executable changed after rejected %s", tc.name)
			}
			updatefixture.AssertInstalledProductAndVersion(t, d.executable, "0.38.1")

			var statusOut, statusErr bytes.Buffer
			if code := Main("0.38.1", []string{"daemon", "status"}, &statusOut, &statusErr); code != 0 {
				t.Fatalf("daemon status failed: %s", statusErr.String())
			}
			statusText := statusOut.String()
			for _, want := range []string{
				"current version  0.38.1",
				"installed        none",
				"pending restart  no",
				"last error",
				tc.wantErr,
			} {
				if !strings.Contains(statusText, want) {
					t.Fatalf("daemon status missing %q: %q", want, statusText)
				}
			}
		})
	}
}

// Nothing to install is said plainly, and nothing is touched.
func TestUpdateReportsAlreadyUpToDate(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.21.2")
	startUpdateFeed(t, "0.21.2", predecessor)
	d := startUpdateDaemon(t, "0.21.2")

	var out, errOut bytes.Buffer
	if code := Main("0.21.2", []string{"update"}, &out, &errOut); code != 0 {
		t.Fatalf("update failed (code %d): %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "✓ already up to date · byspace 0.21.2 is the latest release · nothing was installed") {
		t.Fatalf("unexpected result: %q", out.String())
	}
	if !bytes.Equal(d.executableBytes(t), predecessor) {
		t.Fatalf("an up-to-date install replaced the executable")
	}
}

// A build that is not a release build has no release executable to replace, and the command says
// why instead of installing anything.
func TestUpdateRefusesToInstallOverASourceBuild(t *testing.T) {
	startUpdateFeed(t, "0.25.0", []byte("new-binary"))
	d := startUpdateDaemon(t, "0.21.2-3-gabc123")

	var out, errOut bytes.Buffer
	if code := Main("0.21.2-3-gabc123", []string{"update"}, &out, &errOut); code == 0 {
		t.Fatalf("update reported success over a source build: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "was built from source") {
		t.Fatalf("the refusal did not say why: %q", errOut.String())
	}
	if body := d.executableContents(t); body != "old-binary" {
		t.Fatalf("a refused install replaced the executable with %q", body)
	}
}

func TestUpdateCheckReportsNewerReleaseOnSourceBuild(t *testing.T) {
	startUpdateFeed(t, "0.25.0", []byte("new-binary"))
	d := startUpdateDaemon(t, "0.21.2-3-gabc123")
	var out, errOut bytes.Buffer
	if code := Main("0.21.2-3-gabc123", []string{"update", "check"}, &out, &errOut); code != 0 {
		t.Fatalf("check failed: %s", errOut.String())
	}
	if !strings.Contains(out.String(), "byspace 0.25.0 is available") || d.executableContents(t) != "old-binary" {
		t.Fatalf("check did not report the release without installing: %s", out.String())
	}
}

func TestUpdateDoesNotFallBackWhenLivePIDLockOwnerDoesNotAnswer(t *testing.T) {
	feed := startUpdateFeed(t, "0.25.0", []byte("new-binary"))
	homeDir := t.TempDir()
	t.Setenv("BYSPACE_HOME", homeDir)
	t.Setenv("BYSPACE_HOST", "")
	// A live PID with a listener that cannot answer the daemon health probe.
	listener := httptest.NewServer(http.NotFoundHandler())
	defer listener.Close()
	addr := strings.TrimPrefix(listener.URL, "http://")
	if err := daemon.WritePIDLock(homeDir, daemon.PIDLockInfo{PID: os.Getpid(), Listen: &addr}); err != nil {
		t.Fatal(err)
	}
	if err := runUpdateCmd("0.21.2", nil, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "holds this home's pid lock") {
		t.Fatalf("expected live PID lock refusal, got %v", err)
	}
	if got := feed.lookups.Load(); got != 0 {
		t.Fatalf("offline core looked up %d releases", got)
	}
}
