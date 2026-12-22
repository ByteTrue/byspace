package cli

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func cliHelloAuthOf(t *testing.T, message string) map[string]any {
	t.Helper()
	var hello struct {
		Auth map[string]any `json:"auth"`
	}
	if err := json.Unmarshal([]byte(message), &hello); err != nil {
		t.Fatalf("hello is not JSON: %v", err)
	}
	return hello.Auth
}

func TestCLIHelloPrefersAgentCredential(t *testing.T) {
	t.Setenv("BYSPACE_HOME", t.TempDir())
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "agent-opaque-token")
	t.Setenv("BYSPACE_PASSWORD", "human-password")
	auth := cliHelloAuthOf(t, cliHelloMessage("cid"))
	if auth["kind"] != "agentCredential" || auth["token"] != "agent-opaque-token" {
		t.Fatalf("hello auth = %#v, want per-agent credential", auth)
	}
}

func TestCLIHelloHumanUsesPasswordEnvOrOwnerIPCWithoutAuth(t *testing.T) {
	t.Setenv("BYSPACE_HOME", t.TempDir())
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "human-password")
	auth := cliHelloAuthOf(t, cliHelloMessage("cid"))
	if auth["kind"] != "password" || auth["password"] != "human-password" {
		t.Fatalf("hello auth = %#v, want password from BYSPACE_PASSWORD", auth)
	}
	t.Setenv("BYSPACE_PASSWORD", "")
	if auth := cliHelloAuthOf(t, cliHelloMessage("cid")); auth != nil {
		t.Fatalf("hello auth = %#v, want no auth (owner IPC)", auth)
	}
}

func TestChiefCLIUnixSocketUsesAgentCredential(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("BYSPACE_HOME", homeDir)
	t.Setenv("BYSPACE_AGENT_ID", "agt_unix")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "agent-unix-token")

	// A unix socket path is capped near 104 bytes, and t.TempDir() adds the long test name on top of
	// an already deep macOS TMPDIR.
	socketDir, err := os.MkdirTemp("", "byspace-sock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socketPath := filepath.Join(socketDir, "d")
	listener, err := net.Listen("unix", socketPath)
	if runtime.GOOS == "windows" && err != nil {
		t.Skipf("unix sockets are unavailable on this Windows host: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	mock := startMockChiefDaemonOnListener(t, listener, func(req map[string]any) mockChiefResponse {
		return mockChiefResponse{
			MessageType: "chief.get_status.response",
			Payload: map[string]any{
				"requestId": req["requestId"],
				"status": map[string]any{
					"provider":     "pi",
					"model":        "",
					"thinking":     "",
					"mode":         "yolo",
					"workspaceDir": homeDir,
					"mainAgentId":  "agt_main",
				},
				"error": nil,
			},
		}
	})

	code, stdout, stderr := runChiefCLI(t, "status", "--addr", mock.addr, "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("unix-socket Chief CLI failed (%d): stdout=%q stderr=%q", code, stdout, stderr)
	}
	rec := mock.lastRequest(t)
	auth, _ := rec.Hello["auth"].(map[string]any)
	if auth["kind"] != "agentCredential" || auth["token"] != "agent-unix-token" {
		t.Fatalf("hello auth = %#v, want the agent credential", rec.Hello["auth"])
	}
}
