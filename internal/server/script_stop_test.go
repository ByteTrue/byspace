package server

import (
	"errors"
	"testing"
)

type delayedExitSession struct {
	exited  chan struct{}
	stopErr error
	onStop  func()
}

func (s *delayedExitSession) Terminate() error {
	if s.onStop != nil {
		s.onStop()
	}
	return s.stopErr
}

func (s *delayedExitSession) Exited() <-chan struct{} { return s.exited }

func (s *delayedExitSession) ExitCode() *int {
	code := -1
	return &code
}

type scriptStopFixture struct {
	srv   *Server
	entry *workspaceScript
	sess  *delayedExitSession
}

func newScriptStopFixture(t *testing.T) scriptStopFixture {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	sess := &delayedExitSession{exited: make(chan struct{}), stopErr: errors.New("tree still alive")}
	entry := &workspaceScript{WorkspaceID: "ws", Name: "dev", Status: "running", IsService: true, sess: sess}
	port, err := srv.scriptPorts.Allocate(entry, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	entry.Port = port
	srv.mu.Lock()
	srv.workspaceScripts[srv.scriptKey("ws", "dev")] = entry
	srv.mu.Unlock()
	return scriptStopFixture{srv, entry, sess}
}

func (f scriptStopFixture) publishExit() {
	close(f.sess.exited)
	f.srv.waitForWorkspaceScriptExit(f.entry)
}

func (f scriptStopFixture) stop(t *testing.T, want string) {
	t.Helper()
	if got := f.srv.commands().stopWorkspaceScript("ws", "dev")["lifecycle"]; got != want {
		t.Fatalf("stop returned %v, want %s", got, want)
	}
}

func (f scriptStopFixture) retry(t *testing.T) {
	t.Helper()
	next := &workspaceScript{Name: "next"}
	if f.srv.scriptPorts.reserve(next, f.entry.Port) {
		t.Fatal("failed stop released the live service's port")
	}
	f.sess.stopErr = nil
	f.stop(t, "stopped")
	if !f.srv.scriptPorts.reserve(next, f.entry.Port) {
		t.Fatal("successful stop retained the service's port")
	}
}

func (f scriptStopFixture) checkExit(t *testing.T, want string) {
	t.Helper()
	snapshot := f.srv.workspaceScriptSnapshot("ws", "dev")
	if got := snapshot["lifecycle"]; got != want {
		t.Fatalf("root exit returned %v, want %s", got, want)
	}
	code, _ := snapshot["exitCode"].(*int)
	if code == nil {
		t.Fatal("missing root exit code")
	}
	if *code != -1 {
		t.Fatalf("exit code = %d, want -1", *code)
	}
}

func TestWorkspaceScriptStopBeforeExitNotification(t *testing.T) {
	t.Run("during failed stop", func(t *testing.T) {
		f := newScriptStopFixture(t)
		f.sess.onStop = f.publishExit
		f.stop(t, "running")
		f.sess.onStop = nil
		f.retry(t)
		f.checkExit(t, "stopped")
	})
	t.Run("after failed stop", func(t *testing.T) {
		f := newScriptStopFixture(t)
		f.stop(t, "running")
		f.publishExit()
		f.checkExit(t, "running")
		f.retry(t)
	})
	t.Run("after successful retry", func(t *testing.T) {
		f := newScriptStopFixture(t)
		f.stop(t, "running")
		f.retry(t)
		f.publishExit()
		f.checkExit(t, "stopped")
		if f.srv.scriptPorts.reserve(f.entry, f.entry.Port) {
			t.Fatal("late exit released the next service's port")
		}
	})
}
