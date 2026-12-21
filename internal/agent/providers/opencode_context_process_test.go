package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// This executable is the only provider process these tests launch. It neither
// executes tool commands nor loads the host's OpenCode configuration.
func TestOpenCodeScopedProcessFixture(t *testing.T) {
	if os.Getenv("BYSPACE_TEST_SCOPED_OPENCODE") != "1" {
		return
	}
	if os.Getenv("BYSPACE_AGENT_CREDENTIAL") != "" || os.Getenv("BYSPACE_SUBAGENT_REPORT_TOKEN") != "" {
		fmt.Fprintln(os.Stderr, "agent secret inherited by helper")
		os.Exit(2)
	}
	for _, arg := range os.Args {
		if arg == "--version" {
			fmt.Println("2.0.29")
			os.Exit(0)
		}
	}
	port := ""
	for i, arg := range os.Args {
		if arg == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	tools := map[string]any{}
	environments := map[string]any{}
	nextSession := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/proof":
			mu.Lock()
			defer mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"pid": os.Getpid(), "tools": tools, "environments": environments})
		case r.URL.Path == "/api/experimental/mcp/reject":
			http.Error(w, "controlled configuration rejection", http.StatusBadRequest)
		case strings.HasPrefix(r.URL.Path, "/api/experimental/mcp/"):
			var config map[string]any
			_ = json.NewDecoder(r.Body).Decode(&config)
			mu.Lock()
			tools[strings.TrimPrefix(r.URL.Path, "/api/experimental/mcp/")] = config
			mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(r.URL.Path, "/environment"):
			var input struct {
				Variables map[string]string `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			mu.Lock()
			environments[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/environment")] = input.Variables
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/api/session" && r.Method == http.MethodPost:
			mu.Lock()
			nextSession++
			id := nextSession
			mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":"session-%d-%d"}`, os.Getpid(), id)
		case r.URL.Path == "/api/event":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	if file := os.Getenv("BYSPACE_TEST_SCOPED_ENDPOINT"); file != "" {
		if err := os.WriteFile(file, []byte("http://"+listener.Addr().String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = http.Serve(listener, handler)
	os.Exit(0)
}

func TestOpenCodeOwnedMCPProcessesAreScopedAndRetired(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_SERVER_URL", "")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "parent-credential-never-transmit")
	t.Setenv("BYSPACE_SUBAGENT_REPORT_TOKEN", "parent-report-never-transmit")
	cfg := LaunchConfig{HomeDir: t.TempDir(), Cwd: t.TempDir(), Env: []string{"BYSPACE_TEST_SCOPED_OPENCODE=1"}, MCPServers: map[string]sdk.MCPServerConfig{"same-name": {Type: "stdio", Command: "not-executed"}}}
	args := []string{"-test.run=^TestOpenCodeScopedProcessFixture$", "--"}
	first, err := startOpenCodeSessionWithArgs(cfg, executable, args)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := startOpenCodeSessionWithArgs(cfg, executable, args)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	a := first.(*OpenCodeSession)
	b := second.(*OpenCodeSession)
	if a.baseURL == b.baseURL {
		t.Fatal("same-directory MCP sessions shared a directory-global tool process")
	}
	for _, session := range []*OpenCodeSession{a, b} {
		response, err := session.httpClient.Get(session.baseURL + "/proof")
		if err != nil {
			t.Fatal(err)
		}
		var proof struct {
			Tools map[string]any `json:"tools"`
		}
		err = json.NewDecoder(response.Body).Decode(&proof)
		_ = response.Body.Close()
		if err != nil || proof.Tools["same-name"] == nil {
			t.Fatalf("scoped tool not configured: %v %v", proof, err)
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/proof", nil)
		response, err := a.httpClient.Do(req)
		cancel()
		if err != nil {
			break
		}
		_ = response.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("closed MCP session retained its dedicated helper")
		}
		time.Sleep(10 * time.Millisecond)
	}
	response, err := b.httpClient.Get(b.baseURL + "/proof")
	if err != nil {
		t.Fatalf("closing first retired second's helper: %v", err)
	}
	_ = response.Body.Close()
}

func TestOpenCodeOwnedMCPConfigurationFailureRetiresHelper(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_SERVER_URL", "")
	endpointFile := filepath.Join(t.TempDir(), "endpoint")
	cfg := LaunchConfig{HomeDir: t.TempDir(), Cwd: t.TempDir(), Env: []string{"BYSPACE_TEST_SCOPED_OPENCODE=1", "BYSPACE_TEST_SCOPED_ENDPOINT=" + endpointFile}, MCPServers: map[string]sdk.MCPServerConfig{"reject": {Command: "not-executed"}}}
	session, err := startOpenCodeSessionWithArgs(cfg, executable, []string{"-test.run=^TestOpenCodeScopedProcessFixture$", "--"})
	if session != nil {
		defer session.Close()
	}
	if err == nil {
		t.Fatal("configuration failure was accepted")
	}
	endpoint, readErr := os.ReadFile(endpointFile)
	if readErr != nil {
		t.Fatal(readErr)
	}
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, requestErr := client.Get(string(endpoint) + "/proof")
		if requestErr != nil {
			break
		}
		_ = response.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("failed MCP setup left its helper running")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOpenCodeIdentityOnlySessionsReuseOwnedProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_SERVER_URL", "")
	cfg := LaunchConfig{HomeDir: t.TempDir(), Cwd: t.TempDir(), Env: []string{"BYSPACE_TEST_SCOPED_OPENCODE=1", "BYSPACE_AGENT_ID=first"}}
	args := []string{"-test.run=^TestOpenCodeScopedProcessFixture$", "--"}
	first, err := startOpenCodeSessionWithArgs(cfg, executable, args)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	a := first.(*OpenCodeSession)
	t.Cleanup(a.pool.Shutdown)
	cfg.Env = []string{"BYSPACE_TEST_SCOPED_OPENCODE=1", "BYSPACE_AGENT_ID=second"}
	second, err := startOpenCodeSessionWithArgs(cfg, executable, args)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	b := second.(*OpenCodeSession)
	if a.baseURL != b.baseURL {
		t.Fatal("non-secret identity unnecessarily started another helper")
	}
	response, err := a.httpClient.Get(a.baseURL + "/proof")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var proof struct {
		Environments map[string]map[string]string `json:"environments"`
	}
	if err := json.NewDecoder(response.Body).Decode(&proof); err != nil {
		t.Fatal(err)
	}
	if proof.Environments[a.sessionID]["BYSPACE_AGENT_ID"] != "first" || proof.Environments[b.sessionID]["BYSPACE_AGENT_ID"] != "second" {
		t.Fatalf("shared server lost native session identity: %v", proof)
	}
}
