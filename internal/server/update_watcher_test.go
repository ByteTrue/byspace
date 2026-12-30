package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

// updateWatchTick is how often the daemon's update cadence wakes under a test.
const updateWatchTick = 20 * time.Millisecond

// updateTestClock is the clock the daemon's update cadence reads. It is frozen: only Advance moves
// it, so a ten-second settle window or a six-hour interval costs no real time.
type updateTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *updateTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *updateTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Set moves the clock to an instant, for a test that needs it to sit after something that
// happened in real time.
func (c *updateTestClock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// newUpdateWatchDaemon builds an isolated daemon whose update cadence runs on the test's clock.
// The watcher is not started: a test starts it once the state it needs is in place.
func newUpdateWatchDaemon(t *testing.T, version string) (*Server, *updateTestClock) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	clock := &updateTestClock{now: time.Now()}
	home := filepath.Join(t.TempDir(), "home")
	configureStubFactoryProvider(t, home, "pi", "")
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:             home,
		Version:             version,
		UpdateClock:         clock.Now,
		UpdateWatchInterval: updateWatchTick,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	executable := filepath.Join(t.TempDir(), updatefixture.ExecutableName())
	if err := os.WriteFile(executable, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv.updateExecutable = executable
	return srv, clock
}

// sendSessionFrame writes one session message the way a door does.
func sendSessionFrame(t *testing.T, ctx context.Context, ws *websocket.Conn, message map[string]any) {
	t.Helper()
	frame, err := json.Marshal(map[string]any{"type": "session", "message": message})
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
		t.Fatal(err)
	}
}

// setUpdatePreferences writes the daemon's update preferences through its configuration channel.
func setUpdatePreferences(t *testing.T, ctx context.Context, ws *websocket.Conn, prefs map[string]any) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "daemon.config.set.request",
		"requestId": "req_prefs",
		"config":    map[string]any{"update": prefs},
	})
	resp := readUntilSessionType(t, ctx, ws, "daemon.config.set.response", "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("the daemon rejected the preferences: %s", errText)
	}
}

// installUpdate asks the daemon to install the newest release, the way a door does.
func installUpdate(t *testing.T, ctx context.Context, ws *websocket.Conn) {
	t.Helper()
	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.install.request", "daemon.update.install.response", "req_install")
	if resp["installed"] != true {
		t.Fatalf("install was not accepted: %+v", resp)
	}
}

// watchSession is a provider runtime a lifecycle test drives: a turn runs until the test ends it,
// and a pending permission stays pending until the test answers it.
type watchSession struct {
	*idleStubSession
}

// newWatchSession stores an idle agent and makes it the runtime the daemon launches for it.
func newWatchSession(t *testing.T, srv *Server, agentID string) *watchSession {
	t.Helper()
	sess := &watchSession{idleStubSession: &idleStubSession{}}
	sess.promptHook = sess.startTurn
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return sess, nil }
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	if err := srv.Store().UpsertAgent(store.AgentRecord{
		ID:             agentID,
		Provider:       "pi",
		Cwd:            t.TempDir(),
		WorkspaceID:    "ws_watch",
		CreatedAt:      stamp,
		UpdatedAt:      stamp,
		LastActivityAt: stamp,
		LastStatus:     "idle",
		ManualTitleSet: true,
		Labels:         map[string]string{},
	}); err != nil {
		t.Fatal(err)
	}
	return sess
}

func (s *watchSession) startTurn() {
	s.mu.Lock()
	s.status = "running"
	s.mu.Unlock()
	s.emit(map[string]any{"type": "byspace_turn_started", "turnId": "turn_watch"})
}

func (s *watchSession) finishTurn() {
	s.mu.Lock()
	s.status = "idle"
	s.mu.Unlock()
	s.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "turn_watch"})
}

// pendingPermission makes the runtime ask the user for a permission without running a turn.
func (s *watchSession) pendingPermission(id string) {
	s.mu.Lock()
	s.perms = []map[string]any{{"id": id, "kind": "tool", "title": "Run a command"}}
	s.mu.Unlock()
}

func (s *watchSession) RespondToPermission(string, map[string]any) error {
	s.mu.Lock()
	s.perms = nil
	s.mu.Unlock()
	return nil
}

// loadAgent makes the daemon load the agent's runtime, the way opening its chat does.
func loadAgent(t *testing.T, ctx context.Context, ws *websocket.Conn, agentID string) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "agent.refresh.request",
		"requestId": "req_refresh",
		"agentId":   agentID,
	})
	readUntilSessionType(t, ctx, ws, "agent.refresh.response", "agent_refreshed")
}

// answerPermission resolves the pending permission the way the permission modal does.
func answerPermission(t *testing.T, ctx context.Context, ws *websocket.Conn, agentID, permissionID string) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "agent.permission.respond.request",
		"agentId":   agentID,
		"requestId": permissionID,
		"response":  map[string]any{"behavior": "allow"},
	})
	readUntilSessionType(t, ctx, ws, "agent_permission_resolved", "")
}

// waitForLatestVersion waits until the daemon's snapshot names the release its last lookup found.
func waitForLatestVersion(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		resp, _ := requestUpdate(t, ctx, ws, "daemon.update.get_state.request", "daemon.update.get_state.response", "req_state")
		state := updateStateOf(t, resp)
		if state["latestVersion"] != nil {
			return state
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the daemon never recorded the release it looked up")
	return nil
}

// waitForFeedLookups waits until the daemon has looked the release feed up want times.
func waitForFeedLookups(t *testing.T, feed *updateFeed, want int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if feed.lookups.Load() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the daemon looked the release up %d times, want %d", feed.lookups.Load(), want)
}

// createPendingSchedule stores a schedule whose first run is a day away.
func createPendingSchedule(t *testing.T, ctx context.Context, ws *websocket.Conn) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":        "schedule.create.request",
		"requestId":   "req_schedule",
		"prompt":      "nightly report",
		"cadence":     map[string]any{"type": "every", "everyMs": 24 * 60 * 60 * 1000},
		"runOnCreate": false,
		"target": map[string]any{
			"type":   "new-agent",
			"config": map[string]any{"provider": "mock", "cwd": t.TempDir()},
		},
	})
	resp := readUntilSessionType(t, ctx, ws, "schedule.create.response", "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("the schedule was not created: %s", errText)
	}
}

// Keep the terminal live but quiet after the marker. Exited terminals leave
// the directory before capture or the watcher's output check can observe them.
func markerShell(t *testing.T, marker string) (string, []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		shell, err := exec.LookPath("cmd")
		if err != nil {
			t.Fatal(err)
		}
		return shell, []string{"/d", "/q", "/k", "echo " + marker}
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	return shell, []string{"-c", "echo " + marker + "; read -r line"}
}

// tokenWritingShell returns a shell that writes its terminal-activity token to token.txt and then
// stays quiet, printing nothing at all.
func tokenWritingShell(t *testing.T) (string, []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		shell, err := exec.LookPath("cmd")
		if err != nil {
			t.Fatal(err)
		}
		return shell, []string{"/c", "echo %BYSPACE_ACTIVITY_TOKEN%>token.txt & ping -n 30 127.0.0.1 >nul"}
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	return shell, []string{"-c", "printf %s \"$BYSPACE_ACTIVITY_TOKEN\" > token.txt; sleep 30"}
}

// createTerminal opens a terminal running command, the way the terminal panel does.
func createTerminal(t *testing.T, ctx context.Context, ws *websocket.Conn, cwd, command string, args []string) string {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "terminal.create.request",
		"requestId": "req_terminal",
		"cwd":       cwd,
		"command":   command,
		"args":      args,
	})
	resp := readUntilSessionType(t, ctx, ws, "terminal.create.response", "")
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("the terminal did not start: %s", errText)
	}
	created, _ := resp["terminal"].(map[string]any)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("the terminal response carried no id: %+v", resp)
	}
	return id
}

// capturedTerminalText reads what the terminal has printed so far.
func capturedTerminalText(t *testing.T, ctx context.Context, ws *websocket.Conn, terminalID string) string {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":       "terminal.capture.request",
		"requestId":  "req_capture",
		"terminalId": terminalID,
	})
	resp := readUntilSessionType(t, ctx, ws, "terminal.capture.response", "")
	lines, _ := resp["lines"].([]any)
	var text strings.Builder
	for _, line := range lines {
		text.WriteString(fmt.Sprint(line))
		text.WriteString("\n")
	}
	return text.String()
}

// waitForTerminalOutput waits until the terminal has printed marker.
func waitForTerminalOutput(t *testing.T, ctx context.Context, ws *websocket.Conn, terminalID, marker string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(capturedTerminalText(t, ctx, ws, terminalID), marker) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the terminal never printed %q", marker)
}

// waitForActivityToken reads the token the terminal handed its shell, the way an agent hook does.
func waitForActivityToken(t *testing.T, cwd string) string {
	t.Helper()
	path := filepath.Join(cwd, "token.txt")
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(path); err == nil {
			if token := strings.TrimSpace(string(raw)); token != "" {
				return token
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the terminal never wrote its activity token")
	return ""
}

// reportTerminalActivity posts what a shell hook reports about the agent inside a terminal.
func reportTerminalActivity(t *testing.T, baseURL, terminalID, token, state string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"terminalId": terminalID, "token": token, "state": state})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(baseURL+"/api/terminal-activity", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("the daemon refused the %q activity report: %s", state, resp.Status)
	}
}

// startAgentTurn prompts the agent the way the composer does.
func startAgentTurn(t *testing.T, ctx context.Context, ws *websocket.Conn, agentID string) {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "agent.message.send.request",
		"requestId": "req_turn",
		"agentId":   agentID,
		"text":      "start a long task",
	})
	resp := readUntilSessionType(t, ctx, ws, "agent.message.send.response", "")
	if resp["accepted"] != true {
		t.Fatalf("the daemon did not start a turn: %+v", resp)
	}
}

// requireNoRestartHandoff waits out several watcher passes and fails if the daemon handed a
// restart to the process owner.
func requireNoRestartHandoff(t *testing.T, srv *Server) {
	t.Helper()
	select {
	case got := <-srv.ControlRequests():
		t.Fatalf("the daemon asked the process owner for %+v", got)
	case <-time.After(10 * updateWatchTick):
	}
}

// requireRestartHandoff waits for the daemon to hand the restart to the process owner.
func requireRestartHandoff(t *testing.T, srv *Server) {
	t.Helper()
	select {
	case got := <-srv.ControlRequests():
		if !got.Restart {
			t.Fatalf("the daemon asked the process owner to stop: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the daemon never handed the restart to the process owner")
	}
}

// An installed update sits on disk while the daemon keeps serving the old image. With nothing
// busy, the idle watcher hands the restart to the process owner.
func TestIdleWatcherRelaunchesTheDaemonWhenNothingIsBusy(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, _ := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	installUpdate(t, ctx, ws)

	srv.StartUpdateWatcher()
	requireRestartHandoff(t, srv)
}

// A running turn is work in progress: the pending restart waits for as long as the turn takes.
func TestIdleWatcherWaitsWhileAnAgentTurnIsRunning(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	sess := newWatchSession(t, srv, "agent_watch")
	startAgentTurn(t, ctx, ws, "agent_watch")
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	sess.finishTurn()
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// Work that has just stopped is not idle yet: the pending restart waits out the ten-second settle
// window, so a turn that ends and the next one that starts inside it are never interrupted.
func TestIdleWatcherWaitsOutTheSettleWindowAfterWorkStops(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	sess := newWatchSession(t, srv, "agent_watch")
	startAgentTurn(t, ctx, ws, "agent_watch")
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()
	requireNoRestartHandoff(t, srv)

	sess.finishTurn()
	clock.Advance(9 * time.Second)
	requireNoRestartHandoff(t, srv)

	clock.Advance(2 * time.Second)
	requireRestartHandoff(t, srv)
}

// A permission waiting for an answer is work in progress even when no turn is running: answering
// it is what lets the restart through.
func TestIdleWatcherWaitsWhileAPermissionIsPending(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	sess := newWatchSession(t, srv, "agent_watch")
	sess.pendingPermission("perm_watch")
	loadAgent(t, ctx, ws, "agent_watch")
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	answerPermission(t, ctx, ws, "agent_watch", visiblePermission(t, ctx, ws, "agent_watch"))
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// A terminal that is producing output is work in progress. Once it has been quiet for the settle
// window, the pending restart goes through.
func TestIdleWatcherWaitsWhileATerminalIsProducingOutput(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	command, args := markerShell(t, "byspace-marker")
	terminalID := createTerminal(t, ctx, ws, t.TempDir(), command, args)
	waitForTerminalOutput(t, ctx, ws, terminalID, "byspace-marker")
	clock.Set(time.Now())
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	requireNoRestartHandoff(t, srv)

	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// An idle terminal and a scheduled job that has not fired are not work in progress.
func TestIdleWatcherIgnoresAnIdleTerminalAndAPendingSchedule(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	command, args := markerShell(t, "byspace-marker")
	terminalID := createTerminal(t, ctx, ws, t.TempDir(), command, args)
	waitForTerminalOutput(t, ctx, ws, terminalID, "byspace-marker")
	createPendingSchedule(t, ctx, ws)
	clock.Set(time.Now())
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// A job running in a terminal is work in progress even while it prints nothing: the hook that
// reports it running is what keeps the restart waiting.
func TestIdleWatcherWaitsWhileATerminalJobIsRunning(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)

	cwd := t.TempDir()
	command, args := tokenWritingShell(t)
	terminalID := createTerminal(t, ctx, ws, cwd, command, args)
	token := waitForActivityToken(t, cwd)
	reportTerminalActivity(t, host.URL, terminalID, token, "running")
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	reportTerminalActivity(t, host.URL, terminalID, token, "idle")
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// The daemon runs the periodic check itself. With the default preferences it looks the release up
// as soon as it is up, installs what it finds, and relaunches once nothing is busy; the next check
// is six hours later.
func TestDaemonChecksForUpdatesItselfEverySixHours(t *testing.T) {
	feed := startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")

	srv.StartUpdateWatcher()
	requireRestartHandoff(t, srv)
	if !bytes.Equal(executableBytes(t, srv.updateExecutable), feed.served) {
		t.Fatalf("the scheduled check left unexpected bytes on disk")
	}
	updatefixture.AssertInstalledProductAndVersion(t, srv.updateExecutable, "0.20.3")
	if got := feed.lookups.Load(); got != 1 {
		t.Fatalf("the daemon looked the release up %d times, want 1", got)
	}

	clock.Advance(5*time.Hour + 59*time.Minute)
	time.Sleep(10 * updateWatchTick)
	if got := feed.lookups.Load(); got != 1 {
		t.Fatalf("the daemon looked the release up %d times, want the next check six hours after the first", got)
	}

	clock.Advance(2 * time.Minute)
	waitForFeedLookups(t, feed, 2)
}

// Auto-check off means the daemon never looks the release feed up on its own.
func TestDaemonSkipsThePeriodicCheckWhenAutoCheckIsOff(t *testing.T) {
	feed := startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	srv.StartUpdateWatcher()
	clock.Advance(24 * time.Hour)
	time.Sleep(10 * updateWatchTick)

	if got := feed.lookups.Load(); got != 0 {
		t.Fatalf("the daemon looked the release up %d times with auto-check off", got)
	}
}

// The check interval comes from the daemon configuration: half an hour means half an hour.
func TestPeriodicCheckUsesTheConfiguredInterval(t *testing.T) {
	feed := startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoDownload": false, "checkIntervalMinutes": 30})

	srv.StartUpdateWatcher()
	waitForFeedLookups(t, feed, 1)

	clock.Advance(29 * time.Minute)
	time.Sleep(10 * updateWatchTick)
	if got := feed.lookups.Load(); got != 1 {
		t.Fatalf("the daemon looked the release up %d times, want the next check thirty minutes after the first", got)
	}

	clock.Advance(2 * time.Minute)
	waitForFeedLookups(t, feed, 2)
}

// With auto-download off the scheduled check only reports: the executable stays as it is and no
// restart is pending.
func TestScheduledCheckRespectsNoAutoDownload(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, _ := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoDownload": false})

	srv.StartUpdateWatcher()
	state := waitForLatestVersion(t, ctx, ws)

	if state["latestVersion"] != "0.20.3" || state["updateAvailable"] != true {
		t.Fatalf("the scheduled check did not report the newest release: %+v", state)
	}
	if state["installedVersion"] != nil || state["pendingRestart"] != false {
		t.Fatalf("the scheduled check installed something with auto-download off: %+v", state)
	}
	if body := executableContents(t, srv.updateExecutable); body != "old-binary" {
		t.Fatalf("the scheduled check replaced the executable with %q", body)
	}
	requireNoRestartHandoff(t, srv)
}

// A pending restart waits for as long as the user defers it: with idle auto-restart off nothing
// relaunches, nothing takes the pending restart back, and turning the preference on lets it through.
func TestPendingRestartWaitsIndefinitelyWhileIdleAutoRestartIsOff(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false, "idleAutoRestart": false})
	installUpdate(t, ctx, ws)

	srv.StartUpdateWatcher()
	clock.Advance(72 * time.Hour)
	time.Sleep(10 * updateWatchTick)
	requireNoRestartHandoff(t, srv)

	checked, _ := requestUpdate(t, ctx, ws, "daemon.update.check.request", "daemon.update.check.response", "req_check")
	if state := updateStateOf(t, checked); state["pendingRestart"] != true {
		t.Fatalf("a check took the pending restart back: %+v", state)
	}

	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false, "idleAutoRestart": true})
	requireRestartHandoff(t, srv)
}

// An install that lands after a handed-off restart asks again: the owner may have failed to
// relaunch, and the executable on disk has moved on.
func TestAnInstallAfterAHandedOffRestartAsksAgain(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, _ := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()
	requireRestartHandoff(t, srv)

	startUpdateFeed(t, "0.20.4", updatefixture.BySpaceBinary(t, "0.20.4"))
	installUpdate(t, ctx, ws)
	requireRestartHandoff(t, srv)
}

// A prompt the daemon has admitted but has not handed to the provider yet is work in progress:
// the provider has started no turn, so nothing else would hold the restart, and the message would
// go away with the process.
func TestIdleWatcherWaitsWhileAPromptIsAdmittedButNotHandedOff(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	newWatchSession(t, srv, "agent_watch")
	mp, err := srv.admitPrompt("agent_watch")
	if err != nil {
		t.Fatal(err)
	}
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	srv.releasePromptAdmission(mp)
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// A worktree setup runs the project's own commands. Nothing else reports it as busy, so a restart
// in the middle of one would leave a half-provisioned worktree behind.
func TestIdleWatcherWaitsWhileAWorkspaceSetupIsRunning(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	srv.setupRunsMu.Lock()
	srv.setupRuns = map[string]*workspaceSetupRun{"ws_watch": {done: make(chan struct{})}}
	srv.setupRunsMu.Unlock()
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	srv.setupRunsMu.Lock()
	delete(srv.setupRuns, "ws_watch")
	srv.setupRunsMu.Unlock()
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

func TestIdleRestartCommitFencesPromptAndSetupAdmission(t *testing.T) {
	for _, work := range []string{"prompt", "setup"} {
		t.Run(work, func(t *testing.T) {
			mp := &managedAgent{record: store.AgentRecord{ID: "agent_watch"}}
			srv := &Server{
				store:        store.New(t.TempDir()),
				update:       NewUpdateCore("0.20.2", nil),
				agentRuntime: agentRuntime{agents: map[string]*managedAgent{"agent_watch": mp}},
			}
			srv.update.markRestartPending()
			now := time.Now()
			var release func()
			switch work {
			case "prompt":
				if !srv.holdPromptAdmission(mp) {
					t.Fatal("prompt was refused before restart")
				}
				release = func() { srv.releasePromptAdmission(mp) }
			case "setup":
				if run, err := srv.reserveWorkspaceSetup("ws_watch"); err != nil || run == nil {
					t.Fatalf("setup reservation: %v, %v", run, err)
				}
				release = func() { delete(srv.setupRuns, "ws_watch") }
			}
			if srv.commitIdleRestart(now) {
				t.Fatal("committed a restart with admitted work")
			}
			release()
			if !srv.commitIdleRestart(now.Add(updateSettleWindow)) {
				t.Fatal("restart did not commit once settled")
			}
			if srv.holdPromptAdmission(mp) {
				t.Fatal("prompt admitted after restart committed")
			}
			if _, err := srv.reserveWorkspaceSetup("ws_watch"); !errors.Is(err, errIdleRestartCommitted) {
				t.Fatalf("setup after restart committed: %v", err)
			}
		})
	}
}
