package main_test

import (
	"testing"
	"time"
)

func TestWindowsTerminalInteractiveOutput(t *testing.T) {
	f, _ := startPrivate(t)
	f.ok("daemon", "config", "set", "daemon.terminalProfiles", `[{"id":"shell","name":"Local","command":"cmd.exe","args":["/d","/k"]}]`)
	f.ok("daemon", "reload")
	id := f.ok("terminal", "create", "--cwd", t.TempDir(), "--profile", "shell")["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()

	// Match the result, not the command echoed by the console.
	f.ok("terminal", "send-keys", id, "set /a 318+127", "Enter")
	deadline := time.Now().Add(5 * time.Second)
	for {
		lines := f.ok("terminal", "capture", id)["lines"].([]any)
		for _, line := range lines {
			if line == "445" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing command output: %q", lines)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
