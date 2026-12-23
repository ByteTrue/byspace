package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

// The settings page needs all three buckets. Returning empty lists made every change look
// equally "not applied", so the user could not tell why an edit did nothing.
func TestConfigReloadReportBuckets(t *testing.T) {
	// The listen address is only "owned by the environment" when BYSPACE_LISTEN is actually set;
	// without it the edit is the daemon's to make, and reporting an override would send the user
	// hunting for a variable that is not there.
	t.Setenv("BYSPACE_LISTEN", "127.0.0.1:6778")
	report := configReloadReport(nil, nil, []string{
		"daemon.relayEndpoints",     // reloadable
		"daemon.appendSystemPrompt", // reloadable
		"daemon.listen",             // environment owns it
		"daemon.port",               // restart required
	})

	applied := report["appliedPaths"].([]string)
	restart := report["restartRequiredPaths"].([]string)
	overridden := report["overrideControlledPaths"].([]string)

	if len(applied) != 2 || applied[0] != "daemon.appendSystemPrompt" {
		t.Fatalf("applied = %v", applied)
	}
	if len(restart) != 1 || restart[0] != "daemon.port" {
		t.Fatalf("restart = %v", restart)
	}
	if len(overridden) != 1 || overridden[0] != "daemon.listen" {
		t.Fatalf("overridden = %v", overridden)
	}
}

// A nested setting counts as reloadable when its parent prefix is reloadable: the client only
// sends leaf paths, so a nested key has to match the section it belongs to.
func TestConfigReloadReportMatchesPrefixes(t *testing.T) {
	report := configReloadReport(nil, nil, []string{"daemon.relayEndpoints"})
	if applied := report["appliedPaths"].([]string); len(applied) != 1 {
		t.Fatalf("expected daemon.relayEndpoints to be reloadable, got %v", applied)
	}
}

// The default shell and the daemon password are read from the store on every use, so a reload
// applies them; reporting them as restart-required would schedule a restart nobody needs.
func TestConfigReloadReportTreatsPerRequestSettingsAsReloadable(t *testing.T) {
	// An empty BYSPACE_PASSWORD is how a shell clears the variable, and it owns nothing.
	t.Setenv("BYSPACE_PASSWORD", "")
	report := configReloadReport(nil, nil, []string{
		"daemon.terminalDefaultShell",
		"daemon.auth.password",
	})
	if applied := report["appliedPaths"].([]string); len(applied) != 2 {
		t.Fatalf("applied = %v", applied)
	}
	if restart := report["restartRequiredPaths"].([]string); len(restart) != 0 {
		t.Fatalf("restart = %v", restart)
	}
}

// Only paths whose values actually changed are reported; touching a setting and saving the same
// value must not claim it was applied.
func TestDiffConfigPathsOnlyChanged(t *testing.T) {
	previous := map[string]any{
		"daemon": map[string]any{"appendSystemPrompt": "zh", "relayEndpoints": []any{map[string]any{"id": "relay_a", "label": "A", "address": "relay.example:443"}}},
	}
	next := map[string]any{
		"daemon": map[string]any{"appendSystemPrompt": "en", "relayEndpoints": []any{map[string]any{"id": "relay_a", "label": "A", "address": "relay.example:443"}}},
	}
	changed := diffConfigPaths(previous, next)
	if len(changed) != 1 || changed[0] != "daemon.appendSystemPrompt" {
		t.Fatalf("changed = %v", changed)
	}

	// A removed key is a change too.
	changed = diffConfigPaths(previous, map[string]any{"daemon": map[string]any{}})
	if len(changed) != 2 {
		t.Fatalf("removals must be reported, got %v", changed)
	}
}

// JSON comparison, not Go equality: config values decode into `any`, so 1 and 1.0 are the same
// setting and must not be reported as a change.
func TestValuesEqualAcrossNumericTypes(t *testing.T) {
	if !valuesEqual(1, 1.0) {
		t.Fatal("1 and 1.0 are the same config value")
	}
	if valuesEqual(nil, false) {
		t.Fatal("nil and false differ")
	}
}

// Without the variable present the daemon owns the setting, so the change is the daemon's to make.
// Claiming an override on a daemon started with no BYSPACE_* told the user their edit was ignored
// when it had in fact applied.
func TestConfigReloadReportNeedsTheEnvVarToClaimAnOverride(t *testing.T) {
	report := configReloadReport(nil, nil, []string{"daemon.listen"})

	if overridden := report["overrideControlledPaths"].([]string); len(overridden) != 0 {
		t.Fatalf("overridden = %v, want none without BYSPACE_LISTEN", overridden)
	}
	if restart := report["restartRequiredPaths"].([]string); len(restart) != 1 {
		t.Fatalf("restart = %v, want the listen change to need a restart", restart)
	}
}

// BYSPACE_PASSWORD="" is how a shell clears a variable; it does not mean the environment owns the
// password. A set-but-blank value must therefore fall through to "restart required".
func TestConfigReloadReportBlankPasswordIsNotAnOverride(t *testing.T) {
	t.Setenv("BYSPACE_PASSWORD", "   ")

	report := configReloadReport(nil, nil, []string{"daemon.auth.password"})
	if overridden := report["overrideControlledPaths"].([]string); len(overridden) != 0 {
		t.Fatalf("overridden = %v, want none for a blank password", overridden)
	}

	t.Setenv("BYSPACE_PASSWORD", "hunter2")
	report = configReloadReport(nil, nil, []string{"daemon.auth.password"})
	if overridden := report["overrideControlledPaths"].([]string); len(overridden) != 1 {
		t.Fatalf("overridden = %v, want the password the environment set", overridden)
	}
}

// newReloadDaemon builds an isolated daemon whose update cadence runs on the test's clock and
// whose own periodic check is off, so only what a test does can put a restart pending.
func newReloadDaemon(t *testing.T) (*Server, *updateTestClock) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	// An environment-owned listen address is reported as overridden rather than restart-required,
	// and the tests here are about the daemon's own settings.
	if previous, present := os.LookupEnv("BYSPACE_LISTEN"); present {
		_ = os.Unsetenv("BYSPACE_LISTEN")
		t.Cleanup(func() { _ = os.Setenv("BYSPACE_LISTEN", previous) })
	}
	homeDir := filepath.Join(t.TempDir(), "home")
	store.New(homeDir).SaveDaemonConfig(map[string]any{"update": map[string]any{"autoCheck": false}})
	configureStubFactoryProvider(t, homeDir, "pi", "")
	clock := &updateTestClock{now: time.Now()}
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:             homeDir,
		Version:             "0.20.2",
		UpdateClock:         clock.Now,
		UpdateWatchInterval: updateWatchTick,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, clock
}

// reloadConfig asks the daemon to re-read its configuration, the way a door does, and returns the
// report it answers with.
func reloadConfig(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "daemon.config.reload.request", "requestId": "req_reload"})
	return readUntilSessionType(t, ctx, ws, "daemon.config.reload.response", "")
}

// pendingRestartState reads the pending-restart state every door renders.
func pendingRestartState(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	resp, _ := requestUpdate(t, ctx, ws, "daemon.update.get_state.request", "daemon.update.get_state.response", "req_state")
	return updateStateOf(t, resp)
}

// A reload that reports restart-required paths schedules the restart: the daemon enters the same
// pending-restart state an installed update puts it in, and the idle watcher hands it to the
// process owner.
func TestReloadThatNeedsARestartSchedulesOneForTheNextIdleMoment(t *testing.T) {
	srv, _ := newReloadDaemon(t)
	ctx, ws := dialUpdateSession(t, srv)
	// The listen address is read when the daemon starts; nothing picks it up while it runs.
	srv.Store().SaveDaemonConfig(map[string]any{"listen": "127.0.0.1:6799"})

	report := reloadConfig(t, ctx, ws)
	restartRequired, _ := report["restartRequiredPaths"].([]any)
	if len(restartRequired) != 1 || restartRequired[0] != "daemon.listen" {
		t.Fatalf("restartRequiredPaths = %v, want the listen address", report["restartRequiredPaths"])
	}
	if state := pendingRestartState(t, ctx, ws); state["pendingRestart"] != true {
		t.Fatalf("the reload left the daemon in %+v, want a pending restart", state)
	}

	srv.StartUpdateWatcher()
	select {
	case got := <-srv.ControlRequests():
		if !got.Restart {
			t.Fatalf("the daemon asked the process owner to stop: %+v", got)
		}
		if !strings.Contains(got.Reason, "configuration") {
			t.Fatalf("the owner was told %q, which does not say a configuration change is waiting", got.Reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the idle watcher never picked the scheduled restart up")
	}
}

// The scheduled restart belongs to the idle watcher: work in progress holds it, and it goes
// through once nothing has been busy for the settle window.
func TestReloadThatNeedsARestartWaitsForAnIdleMoment(t *testing.T) {
	srv, clock := newReloadDaemon(t)
	ctx, ws := dialUpdateSession(t, srv)

	sess := newWatchSession(t, srv, "agent_reload")
	startAgentTurn(t, ctx, ws, "agent_reload")
	srv.Store().SaveDaemonConfig(map[string]any{"listen": "127.0.0.1:6799"})
	reloadConfig(t, ctx, ws)
	srv.StartUpdateWatcher()

	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	sess.finishTurn()
	clock.Advance(11 * time.Second)
	requireRestartHandoff(t, srv)
}

// A reload that applies everything schedules nothing. The update preferences are read on every
// pass, so changing one is applied rather than a reason to restart.
func TestReloadThatAppliesEverythingSchedulesNoRestart(t *testing.T) {
	srv, clock := newReloadDaemon(t)
	ctx, ws := dialUpdateSession(t, srv)
	srv.Store().SaveDaemonConfig(map[string]any{"update": map[string]any{"autoDownload": false}})

	report := reloadConfig(t, ctx, ws)
	if paths, _ := report["restartRequiredPaths"].([]any); len(paths) != 0 {
		t.Fatalf("restartRequiredPaths = %v, want none for a change the daemon picks up on its own", paths)
	}
	if state := pendingRestartState(t, ctx, ws); state["pendingRestart"] != false {
		t.Fatalf("a reload that applied everything left %+v, want no pending restart", state)
	}

	srv.StartUpdateWatcher()
	clock.Advance(24 * time.Hour)
	requireNoRestartHandoff(t, srv)
}
