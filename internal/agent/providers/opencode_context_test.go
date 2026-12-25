package providers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOpenCodeExternalSessionRejectsDirectoryMCPBeforeMutation(t *testing.T) {
	var writes atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		_, _ = w.Write([]byte(`{"id":"root"}`))
	}))
	defer peer.Close()
	session, err := StartOpenCodeSession(LaunchConfig{Provider: "opencode", Cwd: t.TempDir(), MCPServers: map[string]sdk.MCPServerConfig{"private": {Command: "unused"}}}, peer.URL)
	if session != nil {
		_ = session.Close()
	}
	if err == nil {
		t.Fatal("external service accepted directory-scoped MCP configuration")
	}
	if writes.Load() != 0 {
		t.Fatalf("external service mutated before refusal: %d writes", writes.Load())
	}
}

func TestOpenCodeSameDirectorySessionContextIsIsolatedAndReleased(t *testing.T) {
	var mu sync.Mutex
	environments := map[string]map[string]string{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/environment") {
			var input struct {
				Variables map[string]string `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/environment")
			mu.Lock()
			environments[id] = input.Variables
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/api/event" {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer peer.Close()
	cwd := t.TempDir()
	t.Setenv("CUSTOM_TOKEN", "never-transmit")
	cfg := LaunchConfig{Cwd: cwd, SessionHandle: "first", Env: []string{"PATH=fixture-path", "BYSPACE_AGENT_ID=agent-one", "BYSPACE_AGENT_CREDENTIAL=never-transmit", "CUSTOM_TOKEN=never-transmit"}}
	first, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	cfg.SessionHandle = "second"
	cfg.Env = append(cfg.Env[:0:0], cfg.Env...)
	cfg.Env[1] = "BYSPACE_AGENT_ID=agent-two"
	second, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	mu.Lock()
	for id, agent := range map[string]string{"first": "agent-one", "second": "agent-two"} {
		env := environments[id]
		if env["BYSPACE_AGENT_ID"] != agent || env["BYSPACE_AGENT_CWD"] != cwd || env["PATH"] != "fixture-path" {
			t.Errorf("%s environment = %v", id, env)
		}
		if env["BYSPACE_AGENT_CREDENTIAL"] != "" || env["CUSTOM_TOKEN"] != "" {
			t.Error("secret entered native session context")
		}
	}
	mu.Unlock()
	cfg.SessionHandle = "first"
	duplicate, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if duplicate != nil {
		_ = duplicate.Close()
	}
	if err == nil {
		t.Fatal("another Agent claimed a live native session")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	if environments["first"]["BYSPACE_AGENT_ID"] != "" {
		t.Error("closed session retained identity")
	}
	if environments["second"]["BYSPACE_AGENT_ID"] != "agent-two" {
		t.Error("closing first changed second")
	}
	mu.Unlock()
	reused, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer reused.Close()
	mu.Lock()
	if environments["first"]["BYSPACE_AGENT_ID"] != "agent-two" {
		t.Error("released native session could not be rebound")
	}
	mu.Unlock()
}
