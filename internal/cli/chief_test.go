package cli

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

type recordedChiefRPC struct {
	Headers http.Header
	Hello   map[string]any
	Request map[string]any
}

type mockChiefResponse struct {
	MessageType string
	Payload     map[string]any
}

type mockChiefDaemon struct {
	server   *httptest.Server
	addr     string
	mu       sync.Mutex
	recorded []recordedChiefRPC
}

func startMockChiefDaemon(t *testing.T, handler func(req map[string]any) mockChiefResponse) *mockChiefDaemon {
	t.Helper()
	return startMockChiefDaemonOnListener(t, nil, handler)
}

func startMockChiefDaemonOnListener(t *testing.T, listener net.Listener, handler func(req map[string]any) mockChiefResponse) *mockChiefDaemon {
	t.Helper()
	mock := &mockChiefDaemon{}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols: []string{"byspace.bearer." + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")},
		})
		if err != nil {
			return
		}
		defer conn.CloseNow()

		ctx := r.Context()
		_, helloBytes, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var hello map[string]any
		_ = json.Unmarshal(helloBytes, &hello)

		serverInfo, _ := json.Marshal(map[string]any{
			"type": "session",
			"message": map[string]any{
				"type": "status",
				"payload": map[string]any{
					"status":   "server_info",
					"serverId": "srv_mock_chief",
					"version":  "test",
				},
			},
		})
		if err := conn.Write(ctx, websocket.MessageText, serverInfo); err != nil {
			return
		}

		for {
			_, reqBytes, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var env struct {
				Type    string         `json:"type"`
				Message map[string]any `json:"message"`
			}
			if err := json.Unmarshal(reqBytes, &env); err != nil {
				return
			}

			mock.mu.Lock()
			mock.recorded = append(mock.recorded, recordedChiefRPC{
				Headers: r.Header.Clone(),
				Hello:   hello,
				Request: env.Message,
			})
			mock.mu.Unlock()

			resp := handler(env.Message)
			outFrame, _ := json.Marshal(map[string]any{
				"type": "session",
				"message": map[string]any{
					"type":    resp.MessageType,
					"payload": resp.Payload,
				},
			})
			if err := conn.Write(ctx, websocket.MessageText, outFrame); err != nil {
				return
			}
		}
	}))
	if listener != nil {
		_ = ts.Listener.Close()
		ts.Listener = listener
	}
	ts.Start()
	t.Cleanup(ts.Close)
	mock.server = ts
	mock.addr = strings.TrimPrefix(ts.URL, "http://")
	if listener != nil {
		mock.addr = listener.Addr().String()
	}
	return mock
}

func (m *mockChiefDaemon) requestsOfType(kind string) []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []map[string]any
	for _, entry := range m.recorded {
		if entry.Request["type"] == kind {
			out = append(out, entry.Request)
		}
	}
	return out
}

func (m *mockChiefDaemon) lastRequest(t *testing.T) recordedChiefRPC {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.recorded) == 0 {
		t.Fatal("expected at least one recorded RPC request")
	}
	return m.recorded[len(m.recorded)-1]
}

func runChiefCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Main("test", append([]string{"chief"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestChiefAdoptRequiresBoundChief(t *testing.T) {
	addr := agentProfileDaemon(t, nil)
	caller := bindProfileCaller(t, addr)
	code, out, _ := runChiefCLI(t, "adopt", "--addr", addr, "--json", caller)
	var receipt struct{ AgentID, Error string }
	if code == 0 || json.Unmarshal([]byte(out), &receipt) != nil || receipt.AgentID != caller || !strings.Contains(receipt.Error, "main Chief") {
		t.Fatalf("adoption by an ordinary agent returned %d, %q", code, out)
	}
}

func TestChiefStatusCLI(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "chief.get_status.request" {
			t.Fatalf("unexpected request type: %v", req["type"])
		}
		return mockChiefResponse{
			MessageType: "chief.get_status.response",
			Payload: map[string]any{
				"requestId": req["requestId"],
				"status": map[string]any{
					"provider":     "pi",
					"model":        "claude-sonnet-4-5",
					"thinking":     "medium",
					"mainAgentId":  "agent_main_1",
					"workspaceDir": "/tmp/chief",
					"telegram": map[string]any{
						"enabled":     true,
						"connected":   true,
						"botUsername": "chief_bot",
					},
				},
			},
		}
	})

	code, stdout, stderr := runChiefCLI(t, "status", "--addr", mock.addr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "claude-sonnet-4-5") || !strings.Contains(stdout, "chief_bot") {
		t.Fatalf("unexpected status output: %s", stdout)
	}
}

func TestChiefOfflineDelegation(t *testing.T) {
	const ref = "references/delegation.md"
	want, err := os.ReadFile(filepath.Join("..", "server", "skills", "byspace", ref))
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"cron list", "heartbeat status", "dream status", "memory sync"} {
		t.Run(cmd, func(t *testing.T) {
			home := t.TempDir()
			code, _, stderr := runChiefCLI(t, append(strings.Fields(cmd), "--home", home)...)
			if code != 0 {
				t.Fatalf("offline %s: %s", cmd, stderr)
			}
			if data, err := os.ReadFile(filepath.Join(home, "chief", ref)); err != nil || string(data) != string(want) {
				t.Fatalf("missing or stale local reference: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(home, "chief", "AGENTS.md")); err != nil || !strings.Contains(string(data), ref) {
				t.Fatalf("missing workspace route: %v", err)
			}
		})
	}
}

func TestChiefCronAndMemoryCLI(t *testing.T) {
	tmpHome := t.TempDir()
	code, stdout, stderr := runChiefCLI(t, "cron", "add", "--home", tmpHome, "--after", "15m", "--prompt", "Drink water", "--desc", "Hydrate")
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "Created cron job") {
		t.Fatalf("unexpected cron add output: %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "cron", "add", "--home", tmpHome, "--at", "2027-01-02 09:30", "--prompt", "Morning review")
	if code != 0 {
		t.Fatalf("expected exit 0 for --at, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "2027-01-02T09:30:00") {
		t.Fatalf("expected normalized RFC3339 RunAt in cron add output, got: %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "cron", "list", "--home", tmpHome)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "Drink water") || !strings.Contains(stdout, "Morning review") {
		t.Fatalf("expected jobs in cron list, got: %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "memory", "sync", "--home", tmpHome)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	agentsMD, err := os.ReadFile(filepath.Join(tmpHome, "chief", "AGENTS.md"))
	if err != nil {
		t.Fatalf("expected AGENTS.md to exist: %v", err)
	}
	if !strings.Contains(string(agentsMD), "<!-- BYCHIEF:CONTEXT:START -->") {
		t.Fatalf("expected context block in AGENTS.md")
	}
}

func TestChiefMemorySyncReportsWhetherTheRegionChanged(t *testing.T) {
	tmpHome := t.TempDir()

	code, stdout, stderr := runChiefCLI(t, "memory", "sync", "--home", tmpHome)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "Synced the workspace context into AGENTS.md") {
		t.Fatalf("the first sync must report a change, got: %s", stdout)
	}

	code, stdout, stderr = runChiefCLI(t, "memory", "sync", "--home", tmpHome)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "already up to date") {
		t.Fatalf("a sync of unchanged files must report no change, got: %s", stdout)
	}

	if err := os.WriteFile(filepath.Join(tmpHome, "chief", "USER.md"), []byte("# User Profile\n\nThe user lives in Berlin.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = runChiefCLI(t, "memory", "sync", "--home", tmpHome)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, stderr)
	}
	if !strings.Contains(stdout, "Synced the workspace context into AGENTS.md") {
		t.Fatalf("a sync after a profile edit must report a change, got: %s", stdout)
	}
	agentsMD, err := os.ReadFile(filepath.Join(tmpHome, "chief", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agentsMD), "The user lives in Berlin.") {
		t.Fatalf("the edited profile is missing from AGENTS.md")
	}
}
