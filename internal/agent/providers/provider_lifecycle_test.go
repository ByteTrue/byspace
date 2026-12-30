package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestMain(m *testing.M) {
	testutil.Offline()
	if os.Getenv("BYSPACE_TEST_STRICT_ACP") == "1" {
		os.Exit(runOpenCodeExplicitACPFixture())
	}
	if os.Getenv("BYSPACE_CLAUDE_QUOTA_PEER") == "1" {
		runClaudeQuotaPeer()
		return
	}
	if os.Getenv("BYSPACE_MUSE_ADMISSION_PEER") == "1" {
		runMuseAdmissionPeer()
		return
	}
	if (os.Getenv("BYSPACE_AGY_FIXTURE") == "1" || os.Getenv("BYSPACE_AGY_SCRIPT") != "" || os.Getenv("BYSPACE_AGY_REPLAY_DIR") != "") && slices.Contains(os.Args, "--version") {
		fmt.Println("1.5.25")
		os.Exit(0)
	}
	if os.Getenv("BYSPACE_MUSE_HELPER") == "1" {
		runMuseMSPHelper()
		return
	}
	switch os.Getenv("BYSPACE_PROVIDER_HELPER") {
	case "offline":
		if !ordinaryBoundaryOK() || os.Getenv("CODEX_TEST_OVERRIDE") != "owned" || !refusesExternal(newOpenCodeHTTPClient("")) {
			os.Exit(2)
		}
		os.Exit(0)
	case "scoped-launch":
		os.Exit(runScopedLaunchHelper())
	case "shutdown-tree", "shutdown-leaf":
		os.Exit(runShutdownTreeHelper())
	case "jsonrpc-error":
		runJSONRPCErrorHelper()
		return
	case "claude-prompt":
		runClaudePromptHelper()
		return
	case "provider-transport":
		os.Exit(runProviderTransportHelper())
	case "acp-conformance":
		os.Exit(runACPConformanceHelper())
	}
	// Re-executed fixtures already receive a test-owned environment. They
	// can be killed or call os.Exit, so only the parent owns cleanup.
	if testutil.HelperInvocation(
		"TestACPDetailsPeer",
		"TestACPDetailsTerminalCommand",
		"TestACPRecoveryPeer",
		"TestAGYFixtureProcess",
		"TestAGYReplayProcess",
		"TestAGYVersionCommandProcess",
		"TestAntigravityPeer",
		"TestAntigravityUsageArgvFixture",
		"TestAntigravityUsageHelper",
		"TestAttachedMuseQuotaPeer",
		"TestClaudeExtraArgsPeer",
		"TestClaudeWithdrawalEcho",
		"TestCodexListSessionsHelperProcess",
		"TestGooseACPFixture",
		"TestIdleNativePeer",
		"TestMuseUsageFailureFixture",
		"TestNativeJobsPeer",
		"TestNativeQuotaPeer",
		"TestNativeUsageAliasFixture",
		"TestOMPImageInputHelperProcess",
		"TestOMPTimeoutPeer",
		"TestOMPUsageCommandFixture",
		"TestOpenCodeExplicitACPFixture",
		"TestOpenCodeNativeStartupFixture",
		"TestOpenCodeScopedProcessFixture",
		"TestOpenCodeTreeHelper",
		"TestPiTimeoutPeer",
		"TestPresetVersionProcess",
		"TestProcessExitSubprocessHelper",
		"TestProviderCommandArgvProcess",
		"TestProviderEnvironmentACPPeer",
		"TestScopedEmptyEnvironmentProcess",
		"TestUnsupportedUsageFixture",
		"TestUsageHelper",
	) {
		os.Exit(m.Run())
	}
	restore := testutil.IsolateProcessEnv()
	code := m.Run()
	restore()
	os.Exit(code)
}

func runJSONRPCErrorHelper() {
	failMethod := os.Getenv("BYSPACE_PROVIDER_HELPER_FAIL_METHOD")
	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				os.Exit(0)
			}
			os.Exit(2)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": map[string]any{}}
		if request["method"] == "model/list" {
			response["result"] = map[string]any{"data": []any{map[string]any{"id": "fixture-model", "isDefault": true}}}
		}
		if request["method"] == failMethod {
			response = map[string]any{
				"jsonrpc": "2.0",
				"id":      request["id"],
				"error":   map[string]any{"code": -32000, "message": "native startup rejected"},
			}
		}
		if err := encoder.Encode(response); err != nil {
			os.Exit(2)
		}
	}
}

func runClaudePromptHelper() {
	encoder := json.NewEncoder(os.Stdout)
	_ = encoder.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "claude-test"})
	decoder := json.NewDecoder(os.Stdin)
	for {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			if err == io.EOF {
				os.Exit(0)
			}
			os.Exit(2)
		}
		if request["type"] != "user" {
			continue
		}
		_ = encoder.Encode(map[string]any{"type": "assistant", "message": map[string]any{
			"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "done"}},
		}})
		_ = encoder.Encode(map[string]any{"type": "result", "session_id": "claude-test", "result": "done"})
	}
}

func TestACPStartReturnsNativeHandshakeErrors(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"initialize", "session/new"} {
		t.Run(method, func(t *testing.T) {
			env := append(os.Environ(),
				"BYSPACE_PROVIDER_HELPER=jsonrpc-error",
				"BYSPACE_PROVIDER_HELPER_FAIL_METHOD="+method,
			)
			sess, err := StartACPSession(LaunchConfig{Provider: "acp-test", Cwd: t.TempDir(), Env: env}, ProviderSpec{
				ID: "acp-test", Binary: exe,
			}, exe)
			if err == nil || !strings.Contains(err.Error(), "native startup rejected") {
				t.Fatalf("StartACPSession() error = %v, want native rejection", err)
			}
			if sess != nil {
				t.Fatalf("failed start returned usable session %+v", sess)
			}
		})
	}
}

func TestACPStartReportsStartupStage(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method string
		stage  ACPStartupStage
	}{
		{method: "initialize", stage: ACPStartupInitialize},
		{method: "session/new", stage: ACPStartupSession},
	} {
		t.Run(tc.method, func(t *testing.T) {
			env := append(os.Environ(),
				"BYSPACE_PROVIDER_HELPER=jsonrpc-error",
				"BYSPACE_PROVIDER_HELPER_FAIL_METHOD="+tc.method,
			)
			_, err := startACPSession(context.Background(), LaunchConfig{Provider: "acp-test", Cwd: t.TempDir(), Env: env}, ProviderSpec{
				ID: "acp-test", Binary: exe,
			}, exe)
			var startupErr *ACPStartupError
			if !errors.As(err, &startupErr) || startupErr.Stage != tc.stage {
				t.Fatalf("startACPSession() error = %v, want stage %q", err, tc.stage)
			}
		})
	}

	t.Run("launch", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing-acp")
		_, err := startACPSession(context.Background(), LaunchConfig{Provider: "acp-test", Cwd: t.TempDir()}, ProviderSpec{
			ID: "acp-test", Binary: missing,
		}, missing)
		var startupErr *ACPStartupError
		if !errors.As(err, &startupErr) || startupErr.Stage != ACPStartupLaunch {
			t.Fatalf("startACPSession() error = %v, want launch stage", err)
		}
	})
}

func requireCodexTestCommand(t *testing.T, exe string, args []string) {
	t.Helper()
	info, err := os.Stat(exe)
	if !filepath.IsAbs(exe) || err != nil || !info.Mode().IsRegular() {
		t.Fatalf("invalid controlled executable %q: %v", exe, err)
	}
	for _, arg := range args {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank controlled argv")
		}
	}
}

func TestCodexStartReturnsNativeHandshakeErrors(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	requireCodexTestCommand(t, exe, nil)
	for _, method := range []string{"initialize", "model/list", "thread/start"} {
		t.Run(method, func(t *testing.T) {
			env := append(os.Environ(),
				"BYSPACE_PROVIDER_HELPER=jsonrpc-error",
				"BYSPACE_PROVIDER_HELPER_FAIL_METHOD="+method,
			)
			sess, err := StartCodexSession(LaunchConfig{Provider: "codex", Cwd: t.TempDir(), Env: env}, exe)
			if err == nil || !strings.Contains(err.Error(), "native startup rejected") {
				t.Fatalf("StartCodexSession() error = %v, want native rejection", err)
			}
			if sess != nil {
				t.Fatalf("failed start returned usable session %+v", sess)
			}
		})
	}
}

func TestOpenCodeStartRejectsFailedOrInvalidSessionCreation(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "native error", status: http.StatusInternalServerError, body: "native create rejected", wantErr: "native create rejected"},
		{name: "missing id", status: http.StatusOK, body: "{}", wantErr: "response has no id"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			sess, err := newHTTPOpenCodeSession(LaunchConfig{Cwd: t.TempDir()}, server.URL)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("newHTTPOpenCodeSession() error = %v, want %q", err, test.wantErr)
			}
			if sess != nil {
				t.Fatalf("failed start returned usable session %+v", sess)
			}
		})
	}
}
