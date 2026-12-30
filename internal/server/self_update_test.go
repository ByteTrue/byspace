package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

// updateFeed is a release host a test re-points between requests: the daemon reads the feed and the
// payload when a request arrives, not when the host starts.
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

func newUpdateTestDaemon(t *testing.T, version string) (*Server, string) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: version}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	executable := filepath.Join(t.TempDir(), updatefixture.ExecutableName())
	if err := os.WriteFile(executable, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.updateExecutable = executable
	return srv, executable
}

func dialUpdateSession(t *testing.T, srv *Server) (context.Context, *websocket.Conn) {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"cli_update","clientType":"browser","protocolVersion":1}`))
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ctx, ws
}

// requestUpdate sends one daemon.update request and reads until its response, returning the
// response payload and the phases the daemon reported on the way.
func requestUpdate(t *testing.T, ctx context.Context, ws *websocket.Conn, requestType, responseType, requestID string) (map[string]any, []string) {
	t.Helper()
	frame, _ := json.Marshal(map[string]any{
		"type":    "session",
		"message": map[string]any{"type": requestType, "requestId": requestID},
	})
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatal(err)
	}
	var phases []string
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for %s: %v", responseType, err)
		}
		if payload, ok := matchSessionFrame(data, "daemon.update.progress", ""); ok {
			phase, _ := payload["phase"].(string)
			if len(phases) == 0 || phases[len(phases)-1] != phase {
				phases = append(phases, phase)
			}
			continue
		}
		if payload, ok := matchSessionFrame(data, responseType, ""); ok {
			return payload, phases
		}
	}
}

func updateStateOf(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	state, ok := payload["state"].(map[string]any)
	if !ok {
		t.Fatalf("response carried no state: %+v", payload)
	}
	return state
}

func executableBytes(t *testing.T, executable string) []byte {
	t.Helper()
	body, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func executableContents(t *testing.T, executable string) string {
	t.Helper()
	return string(executableBytes(t, executable))
}

// assertNoRestartAsked waits out the window an install would have used to hand a restart to the
// process owner. The old update RPC asked in the same breath as it installed.
func assertNoRestartAsked(t *testing.T, srv *Server) {
	t.Helper()
	select {
	case got := <-srv.ControlRequests():
		t.Fatalf("the daemon asked the process owner for %+v; installing must not restart", got)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestDaemonUpdateCheckReportsTheNewestReleaseWithoutInstalling(t *testing.T) {
	startUpdateFeed(t, "0.20.3", []byte("new-binary"))
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.check.request", "daemon.update.check.response", "req_check")
	state := updateStateOf(t, resp)

	if state["latestVersion"] != "0.20.3" || state["updateAvailable"] != true {
		t.Fatalf("check did not report the newest release: %+v", state)
	}
	if state["installedVersion"] != nil || state["pendingRestart"] != false {
		t.Fatalf("a check installed something: %+v", state)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("a check replaced the executable with %q", body)
	}
}

// The tray's and the web card's "Check for updates" is one daemon operation: the daemon looks the
// newest release up and installs what it found only when its own auto-download preference allows
// it. No door reads the preference or chooses between a check and an install.
func TestDaemonUpdateCheckAndInstallFollowsTheAutoDownloadPreference(t *testing.T) {
	for name, tc := range map[string]struct {
		autoDownload bool
	}{
		"auto-download on":  {true},
		"auto-download off": {false},
	} {
		t.Run(name, func(t *testing.T) {
			payload := updatefixture.BySpaceBinary(t, "0.20.3")
			startUpdateFeed(t, "0.20.3", payload)
			srv, executable := newUpdateTestDaemon(t, "0.20.2")
			ctx, ws := dialUpdateSession(t, srv)
			setUpdatePreferences(t, ctx, ws, map[string]any{"autoDownload": tc.autoDownload})

			resp, _ := requestUpdate(t, ctx, ws, "daemon.update.check_and_install.request", "daemon.update.check_and_install.response", "req_door")
			state := updateStateOf(t, resp)

			if state["latestVersion"] != "0.20.3" {
				t.Fatalf("the check did not report the newest release: %+v", state)
			}
			if !tc.autoDownload {
				if resp["installed"] != false || resp["refusal"] != nil {
					t.Fatalf("with auto-download off the check installed something: %+v", resp)
				}
				if state["updateAvailable"] != true || state["installedVersion"] != nil || state["pendingRestart"] != false {
					t.Fatalf("with auto-download off the check did not only report the release: %+v", state)
				}
				if body := executableContents(t, executable); body != "old-binary" {
					t.Fatalf("with auto-download off the executable became %q", body)
				}
				return
			}
			if resp["installed"] != true || resp["refusal"] != nil {
				t.Fatalf("with auto-download on the check installed nothing: %+v", resp)
			}
			if state["installedVersion"] != "0.20.3" || state["pendingRestart"] != true {
				t.Fatalf("with auto-download on the daemon did not enter a pending restart: %+v", state)
			}
			if !bytes.Equal(executableBytes(t, executable), payload) {
				t.Fatalf("with auto-download on the executable bytes differed from verified release payload")
			}
			updatefixture.AssertInstalledProductAndVersion(t, executable, "0.20.3")
		})
	}
}

// The install door is unconditional: `byspace update` installs what the daemon finds whatever
// the auto-download preference says. Only the app doors' check consults the preference.
func TestDaemonUpdateInstallIgnoresTheAutoDownloadPreference(t *testing.T) {
	payload := updatefixture.BySpaceBinary(t, "0.20.3")
	startUpdateFeed(t, "0.20.3", payload)
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoDownload": false})

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != true || resp["refusal"] != nil {
		t.Fatalf("an install was refused because of the auto-download preference: %+v", resp)
	}
	if !bytes.Equal(executableBytes(t, executable), payload) {
		t.Fatalf("the executable bytes differed from verified release payload")
	}
	updatefixture.AssertInstalledProductAndVersion(t, executable, "0.20.3")
}

func TestDaemonUpdateInstallReplacesTheExecutableAndWaitsForARestart(t *testing.T) {
	payload := updatefixture.BySpaceBinary(t, "0.20.3")
	startUpdateFeed(t, "0.20.3", payload)
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	resp, phases := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != true || resp["refusal"] != nil {
		t.Fatalf("install was not accepted: %+v", resp)
	}
	state := updateStateOf(t, resp)
	if state["currentVersion"] != "0.20.2" || state["installedVersion"] != "0.20.3" || state["pendingRestart"] != true {
		t.Fatalf("the daemon did not enter a pending restart: %+v", state)
	}
	if !bytes.Equal(executableBytes(t, executable), payload) {
		t.Fatalf("the executable bytes differed from verified release payload")
	}
	updatefixture.AssertInstalledProductAndVersion(t, executable, "0.20.3")
	if want := []string{"checking", "downloading", "installing", "complete"}; !slices.Equal(phases, want) {
		t.Fatalf("phases = %v, want %v", phases, want)
	}
	assertNoRestartAsked(t, srv)

	// The running daemon keeps serving the old image: it still answers, still as 0.20.2.
	after, _ := requestUpdate(t, ctx, ws, "daemon.update.get_state.request", "daemon.update.get_state.response", "req_state")
	stateAfter := updateStateOf(t, after)
	if stateAfter["currentVersion"] != "0.20.2" || stateAfter["pendingRestart"] != true {
		t.Fatalf("the state after the install: %+v", stateAfter)
	}
}

func TestDaemonUpdateInstallRefusesDevelopmentMode(t *testing.T) {
	t.Setenv("BYSPACE_DEV_MODE", "1")
	startUpdateFeed(t, "0.20.3", []byte("new-binary"))
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_dev_install")
	if resp["installed"] != false || resp["refusal"] != UpdateRefusalNotReleaseBuild {
		t.Fatalf("development install response = %+v, want not_a_release_build refusal", resp)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("development mode replaced the executable with %q", body)
	}
}

func TestDaemonUpdateInstallRefusesAReleaseWithoutChecksums(t *testing.T) {
	feed := startUpdateFeed(t, "0.20.3", []byte("new-binary"))
	feed.checksum = ""
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != false || resp["refusal"] != "checksum_missing" {
		t.Fatalf("an unverifiable release was not refused: %+v", resp)
	}
	if state := updateStateOf(t, resp); state["pendingRestart"] != false {
		t.Fatalf("a refused install left a pending restart: %+v", state)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("a refused install replaced the executable with %q", body)
	}
}

func TestDaemonUpdateInstallRejectsATamperedDownload(t *testing.T) {
	feed := startUpdateFeed(t, "0.20.3", []byte("new-binary"))
	feed.served = []byte("tampered-by-a-mirror")
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != false || resp["refusal"] != nil {
		t.Fatalf("a tampered download was not rejected as a failure: %+v", resp)
	}
	state := updateStateOf(t, resp)
	failure, _ := state["error"].(string)
	if !strings.Contains(failure, "SHA-256 mismatch") || state["pendingRestart"] != false {
		t.Fatalf("the state after a tampered download: %+v", state)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("a tampered download replaced the executable with %q", body)
	}
}

func TestDaemonUpdateInstallRefusesAnOlderRelease(t *testing.T) {
	startUpdateFeed(t, "0.20.1", []byte("older-binary"))
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != false || resp["refusal"] != "not_newer" {
		t.Fatalf("a downgrade was not refused: %+v", resp)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("a downgrade replaced the executable with %q", body)
	}
}

func TestDaemonUpdateOnlyOffersAndInstallsReleasesNewerThanThePendingInstall(t *testing.T) {
	bin38 := updatefixture.BySpaceBinary(t, "0.38.0")
	bin39 := updatefixture.BySpaceBinary(t, "0.39.0")
	firstFeed := startUpdateFeed(t, "0.38.0", bin38)
	srv, executable := newUpdateTestDaemon(t, "0.36.0")
	ctx, ws := dialUpdateSession(t, srv)

	first, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_first")
	if first["installed"] != true {
		t.Fatalf("initial install failed: %+v", first)
	}

	startUpdateFeed(t, "0.37.0", []byte("binary-0.37.0"))
	check, _ := requestUpdate(t, ctx, ws, "daemon.update.check.request", "daemon.update.check.response", "req_check")
	if state := updateStateOf(t, check); state["latestVersion"] != "0.37.0" || state["updateAvailable"] != false {
		t.Errorf("a stale release was offered as an update: %+v", state)
	}
	older, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_older")
	if older["installed"] != false || older["refusal"] != "not_newer" {
		t.Errorf("a downgrade was not refused: %+v", older)
	}
	if state := updateStateOf(t, older); state["installedVersion"] != "0.38.0" || state["pendingRestart"] != true {
		t.Errorf("the pending install changed: %+v", state)
	}
	if !bytes.Equal(executableBytes(t, executable), bin38) {
		t.Errorf("a downgrade replaced the executable")
	}

	newFeed := startUpdateFeed(t, "0.39.0", bin39)
	check, _ = requestUpdate(t, ctx, ws, "daemon.update.check.request", "daemon.update.check.response", "req_check_newer")
	if state := updateStateOf(t, check); state["latestVersion"] != "0.39.0" || state["updateAvailable"] != true {
		t.Fatalf("a newer release was not offered: %+v", state)
	}
	if version, digest := srv.update.installedImage(); version != firstFeed.version || digest != firstFeed.checksum {
		t.Fatal("check-only or refused update changed the verified successor")
	}
	newer, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_newer")
	if state := updateStateOf(t, newer); newer["installed"] != true || state["installedVersion"] != "0.39.0" || state["pendingRestart"] != true {
		t.Fatalf("the newer release did not supersede the pending install: %+v", newer)
	}
	if version, digest := srv.update.installedImage(); version != newFeed.version || digest != newFeed.checksum {
		t.Fatal("successful install did not supersede the verified successor")
	}
	if !bytes.Equal(executableBytes(t, executable), bin39) {
		t.Fatalf("the newer install left unexpected bytes on disk")
	}
	updatefixture.AssertInstalledProductAndVersion(t, executable, "0.39.0")
}

func TestDaemonUpdateRejectsWrongExecutableWithoutDisruptingLiveTerminal(t *testing.T) {
	predecessor := updatefixture.BySpaceBinary(t, "0.38.1")
	wrongProduct := updatefixture.WrongProductBinary(t, "0.38.2")

	for _, door := range []struct {
		name     string
		reqType  string
		respType string
	}{
		{"install", "daemon.update.install.request", "daemon.update.install.response"},
		{"check_and_install", "daemon.update.check_and_install.request", "daemon.update.check_and_install.response"},
	} {
		for _, tc := range []struct {
			name    string
			payload []byte
			wantErr string
		}{
			{"wrong version 0.38.1 as 0.38.2", predecessor, `reports version "0.38.1", want "0.38.2"`},
			{"16 plain-text bytes", []byte("not-a-real-bin!\n"), "not a valid"},
			{"wrong product executable", wrongProduct, "wrong product executable"},
		} {
			t.Run(door.name+"/"+tc.name, func(t *testing.T) {
				startUpdateFeed(t, "0.38.2", tc.payload)
				srv, executable := newUpdateTestDaemon(t, "0.38.1")
				if err := os.WriteFile(executable, predecessor, 0o755); err != nil {
					t.Fatal(err)
				}
				ctx, ws := dialUpdateSession(t, srv)
				setUpdatePreferences(t, ctx, ws, map[string]any{"autoDownload": true})

				command, args := markerShell(t, "worker-alive-before")
				termID := createTerminal(t, ctx, ws, t.TempDir(), command, args)
				waitForTerminalOutput(t, ctx, ws, termID, "worker-alive-before")

				resp, _ := requestUpdate(t, ctx, ws, door.reqType, door.respType, "req_bad")
				if resp["installed"] != false || resp["refusal"] != nil {
					t.Fatalf("bad executable was not rejected as failure: %+v", resp)
				}
				state := updateStateOf(t, resp)
				failure, _ := state["error"].(string)
				if !strings.Contains(failure, tc.wantErr) {
					t.Fatalf("error = %q, want substring %q", failure, tc.wantErr)
				}
				if state["pendingRestart"] != false || state["installedVersion"] != nil {
					t.Fatalf("rejected update left pending restart or installed version: %+v", state)
				}
				if ver, digest := srv.update.installedImage(); ver != "" || digest != "" {
					t.Fatalf("rejected update issued successor receipt (%q, %q)", ver, digest)
				}
				if !bytes.Equal(executableBytes(t, executable), predecessor) {
					t.Fatalf("predecessor executable changed after rejection")
				}
				updatefixture.AssertInstalledProductAndVersion(t, executable, "0.38.1")
				assertNoRestartAsked(t, srv)

				// Active terminal remains intact and usable with zero disruption.
				if !strings.Contains(capturedTerminalText(t, ctx, ws, termID), "worker-alive-before") {
					t.Fatalf("active terminal was disrupted by rejected update")
				}
			})
		}
	}
}

func TestDaemonUpdateInstallRefusesASourceBuild(t *testing.T) {
	startUpdateFeed(t, "0.20.3", []byte("new-binary"))
	srv, executable := newUpdateTestDaemon(t, "0.20.2-3-gabc123")
	ctx, ws := dialUpdateSession(t, srv)

	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != false || resp["refusal"] != "not_a_release_build" {
		t.Fatalf("a source build was not refused: %+v", resp)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("a source build replaced the executable with %q", body)
	}
}

func TestRestartNowAfterAnInstallReachesTheProcessOwnerImmediately(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, _ := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	if resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install"); resp["installed"] != true {
		t.Fatalf("install was not accepted: %+v", resp)
	}
	assertNoRestartAsked(t, srv)

	frame, _ := json.Marshal(map[string]any{
		"type":    "session",
		"message": map[string]any{"type": "daemon.restart.request", "requestId": "req_restart", "reason": "apply the installed update"},
	})
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatal(err)
	}
	ack := readUntilSessionType(t, ctx, ws, "daemon.restart.response", "restart_requested")
	if ack["requestId"] != "req_restart" {
		t.Fatalf("restart ack carried requestId %v", ack["requestId"])
	}
	select {
	case got := <-srv.ControlRequests():
		if !got.Restart || got.Reason != "apply the installed update" {
			t.Fatalf("the owner was handed %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("restart now never reached the process owner")
	}
}

func TestTheRetiredUpdateRequestInstallsNothing(t *testing.T) {
	startUpdateFeed(t, "0.20.3", []byte("new-binary"))
	srv, executable := newUpdateTestDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)

	frame, _ := json.Marshal(map[string]any{
		"type":    "session",
		"message": map[string]any{"type": "daemon.update.request", "requestId": "req_retired", "version": "0.20.3"},
	})
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatal(err)
	}
	denied := readUntilSessionType(t, ctx, ws, "status", "error")
	if !strings.Contains(denied["error"].(string), "daemon.update.request") {
		t.Fatalf("the retired request was not refused: %+v", denied)
	}
	if body := executableContents(t, executable); body != "old-binary" {
		t.Fatalf("the retired request replaced the executable with %q", body)
	}
	assertNoRestartAsked(t, srv)
}
