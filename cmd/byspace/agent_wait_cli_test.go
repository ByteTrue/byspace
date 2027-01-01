package main_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestAgentWaitFailureCLI(t *testing.T) {
	f, _, _, id := conversation(t, "test")
	if got := f.ok("agent", "wait", id); got["status"] != "error" || got["message"] != "Prompt rejected" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-q"}, id},
		{[]string{"-o", "yaml"}, "status: \"error\""},
		{nil, "AGENT ID"},
	} {
		cmd := exec.Command(binary, append([]string{"--home", f.home, "wait", id}, tc.args...)...)
		cmd.Env = f.env
		if data, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(data), tc.want) {
			t.Fatalf("%s %v", data, err)
		}
	}
}

func TestAgentWaitCLI(t *testing.T) {
	f, _, _, id := conversation(t, "hold")
	got := f.ok("agent", "wait", id[:10], "--timeout", "0m1s")
	if len(got) != 3 || got["agentId"] != id || got["status"] != "timeout" || !strings.Contains(got["message"].(string), "within 1 second.") || !strings.Contains(got["message"].(string), "[User] hold") {
		t.Fatal(got)
	}
	f.ok("agent", "stop", id)
	if got = f.ok("wait", id); got["status"] != "idle" || !strings.HasPrefix(got["message"].(string), "Agent is idle.") {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		args []string
		code string
	}{
		{[]string{"agent", "wait", "unknown"}, "AGENT_NOT_FOUND"},
		{[]string{"wait"}, "MISSING_AGENT_ID"},
		{[]string{"wait", id, "--timeout=0"}, "INVALID_TIMEOUT"},
		{[]string{"agent", "wait", id, "--timeout", "1.5"}, "INVALID_TIMEOUT"},
	} {
		data, err := f.cmd(tc.args...).CombinedOutput()
		var fail struct {
			Error struct{ Code, Details string }
		}
		if err == nil || json.Unmarshal(data, &fail) != nil || fail.Error.Code != tc.code || fail.Error.Details == "" {
			t.Fatalf("%s %v", data, err)
		}
	}
	if got = f.ok("agent", "send", id, "wait for approval"); got["status"] != "permission" {
		t.Fatal(got)
	}
	if got = f.ok("agent", "wait", id, "--timeout=1m"); got["status"] != "permission" || !strings.HasPrefix(got["message"].(string), "Agent is waiting for permission: ") {
		t.Fatal(got)
	}
}
