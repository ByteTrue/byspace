package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const testAgentMCPInitializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"agent-mcp-test","version":"1.0.0"}}}`

var testAgentMCPTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func agentMCPTestHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func postAgentMCPRaw(t *testing.T, client *http.Client, endpoint, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(testAgentMCPInitializeBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func listAgentMCPToolsWithClient(t *testing.T, endpoint string, client *http.Client) ([]string, error) {
	t.Helper()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "agent-mcp-test", Version: "0.0.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	result, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names, nil
}

func TestAgentMCPTokenStoreIssuesHashedTokensAndPersists(t *testing.T) {
	home := t.TempDir()
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store := newAgentMCPTokenStore(home)
	store.now = func() time.Time { return fixed }

	if token := store.get("agt_a"); token != "" {
		t.Fatalf("get before issue = %q", token)
	}
	first, err := store.issue("agt_a")
	if err != nil {
		t.Fatal(err)
	}
	if !testAgentMCPTokenPattern.MatchString(first) {
		t.Fatalf("token format = %q", first)
	}
	again, err := store.issue("agt_a")
	if err != nil || again != first {
		t.Fatalf("issue reuse = %q, %v (want %q)", again, err, first)
	}
	if got := store.get("agt_a"); got != first {
		t.Fatalf("get = %q, want issued token", got)
	}
	second, err := store.issue("agt_b")
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatal("distinct agents received the same token")
	}
	tamperedLast := "A"
	if strings.HasSuffix(first, "A") {
		tamperedLast = "B"
	}
	for _, token := range []string{"", "not-a-token", first[:len(first)-1] + tamperedLast} {
		if agentID, ok := store.resolve(token); ok || agentID != "" {
			t.Fatalf("tampered/unknown token %q resolved as %q", token, agentID)
		}
	}
	if agentID, ok := store.resolve(first); !ok || agentID != "agt_a" {
		t.Fatalf("resolve(first) = %q, %v", agentID, ok)
	}
	if agentID, ok := store.resolve(second); !ok || agentID != "agt_b" {
		t.Fatalf("resolve(second) = %q, %v", agentID, ok)
	}

	path := filepath.Join(home, "agent-mcp-tokens.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), first) || strings.Contains(string(raw), second) {
		t.Fatal("token registry persisted plaintext tokens")
	}
	if !strings.Contains(string(raw), agentMCPTestHash(first)) || !strings.Contains(string(raw), agentMCPTestHash(second)) {
		t.Fatalf("token registry missing sha256 hashes: %s", raw)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("token registry mode = %v err=%v, want 0600", info, err)
		}
	}

	// A new store loads hashes without needing plaintext and can still resolve presented tokens.
	reopened := newAgentMCPTokenStore(home)
	if agentID, ok := reopened.resolve(first); !ok || agentID != "agt_a" {
		t.Fatalf("reopened resolve = %q, %v", agentID, ok)
	}
	if got := reopened.get("agt_a"); got != "" {
		t.Fatalf("reopened retained plaintext token %q", got)
	}
	// Issuing for a hashed-only entry rotates it because plaintext is intentionally unavailable.
	rotated, err := reopened.issue("agt_a")
	if err != nil {
		t.Fatal(err)
	}
	if rotated == first || !testAgentMCPTokenPattern.MatchString(rotated) {
		t.Fatalf("rotated token = %q", rotated)
	}
	if _, ok := reopened.resolve(first); ok {
		t.Fatal("old hash still resolved after rotation")
	}
	if agentID, ok := reopened.resolve(rotated); !ok || agentID != "agt_a" {
		t.Fatalf("rotated resolve = %q, %v", agentID, ok)
	}

	if err := reopened.revoke("agt_a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.resolve(rotated); ok {
		t.Fatal("revoked token resolved")
	}
	if _, ok := reopened.resolve(second); !ok {
		t.Fatal("revoking one agent invalidated another")
	}
	if err := reopened.revoke("unknown-agent"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mustReadFile(t, path)), agentMCPTestHash(rotated)) {
		t.Fatal("revoked token hash remained in registry file")
	}
	if err := reopened.clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.resolve(second); ok {
		t.Fatal("clear left a token active")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clear left registry file: %v", err)
	}

	// A malformed registry grants nothing and is repaired by the next write.
	if err := os.WriteFile(path, []byte(`{"version":1,"tokens":[{"agentId":"agt_bad","tokenHash":"not-a-hash"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := newAgentMCPTokenStore(home)
	if _, ok := bad.resolve("anything"); ok {
		t.Fatal("malformed registry entry granted access")
	}
	valid, err := bad.issue("agt_repaired")
	if err != nil {
		t.Fatal(err)
	}
	repaired := newAgentMCPTokenStore(home)
	if agentID, ok := repaired.resolve(valid); !ok || agentID != "agt_repaired" {
		t.Fatalf("repaired registry resolve = %q, %v", agentID, ok)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func testAgentMCPInjectedConfig(t *testing.T, launch providers.LaunchConfig) (string, string) {
	t.Helper()
	server, ok := launch.MCPServers["byspace"]
	if !ok {
		t.Fatalf("launch MCP servers missing internal byspace entry: %+v", launch.MCPServers)
	}
	if server.Type != "http" || !strings.HasSuffix(server.URL, "/_internal/mcp/agents") {
		t.Fatalf("injected byspace MCP server = %+v", server)
	}
	if strings.Contains(server.URL, "callerAgentId") {
		t.Fatalf("injected MCP URL should rely on token binding, got %q", server.URL)
	}
	auth := server.Headers["Authorization"]
	for _, prefix := range []string{"Bearer ", "bearer "} {
		if strings.HasPrefix(auth, prefix) {
			token := strings.TrimPrefix(auth, prefix)
			if !testAgentMCPTokenPattern.MatchString(token) {
				t.Fatalf("injected capability token format = %q", token)
			}
			return server.URL, token
		}
	}
	t.Fatalf("injected byspace MCP server missing bearer Authorization header: %+v", server.Headers)
	return "", ""
}

func TestAgentMCPEndpointLaunchInjectionAndAgentAuthz(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	var launchesMu sync.Mutex
	var launches []providers.LaunchConfig
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launchesMu.Lock()
		launches = append(launches, cfg)
		launchesMu.Unlock()
		return providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), nil
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	parsed, _ := url.Parse(ts.URL)
	srv.mu.Lock()
	srv.listenAddr = parsed.Host
	srv.mu.Unlock()
	endpoint := ts.URL + "/_internal/mcp/agents"

	agent := createTestAgent(t, srv, map[string]any{
		"requestId": "agent_mcp",
		"config":    map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	launchesMu.Lock()
	if len(launches) != 1 {
		launchesMu.Unlock()
		t.Fatalf("launches = %d, want 1", len(launches))
	}
	launch := launches[0]
	launchesMu.Unlock()
	mcpURL, token := testAgentMCPInjectedConfig(t, launch)
	if mcpURL != endpoint {
		t.Fatalf("injected MCP URL = %q, want %q", mcpURL, endpoint)
	}
	if launch.DisableTools || launch.NoSession {
		t.Fatalf("unexpected toolless launch: %+v", launch)
	}

	// The persisted agent record must never contain the capability token or internal MCP URL.
	agentFiles := 0
	_ = filepath.Walk(filepath.Join(home, "agents"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		agentFiles++
		content := string(mustReadFile(t, path))
		if strings.Contains(content, token) || strings.Contains(content, "/_internal/mcp/agents") {
			t.Fatalf("persisted agent file %s leaked internal MCP config: %s", path, content)
		}
		return nil
	})
	if agentFiles == 0 {
		t.Fatal("no persisted agent files were checked")
	}

	// Unauthenticated, malformed and unknown credentials fail closed even on a passwordless daemon.
	for _, header := range []string{"", "Bearer unknown-token", "Basic abc", "Bearer a b"} {
		req, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(testAgentMCPInitializeBody))
		req.Header.Set("Content-Type", "application/json")
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("auth header %q = %d, want 401", header, resp.StatusCode)
		}
	}

	// A capability token is bound to its agent id; a mismatched query is forbidden.
	status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint+"?callerAgentId=agt_someone_else", token)
	if status != http.StatusForbidden || !strings.Contains(body, "callerAgentId does not match token") {
		t.Fatalf("mismatched callerAgentId = %d %s, want 403", status, body)
	}
	status, body = postAgentMCPRaw(t, http.DefaultClient, endpoint+"?callerAgentId=", token)
	if status != http.StatusForbidden {
		t.Fatalf("empty callerAgentId query = %d %s, want 403", status, body)
	}

	// The matching query and the bare token both authenticate and expose the agent's semantic tool set.
	for _, target := range []string{endpoint, endpoint + "?callerAgentId=" + url.QueryEscape(agent.ID)} {
		tools, err := listMCPToolsAt(t, target, token)
		if err != nil {
			t.Fatalf("agent MCP connect %s: %v", target, err)
		}
		have := map[string]bool{}
		for _, name := range tools {
			have[name] = true
		}
		if !have["update_agent"] || !have["set_agent_mode"] || !have["list_agents"] {
			t.Fatalf("agent tools missing workspace tools: %v", tools)
		}
		if have["list_hosts"] || have["create_schedule"] || have["list_providers"] {
			t.Fatalf("agent token exposed daemon/automation tools: %v", tools)
		}
	}

	// Revoking/archiving the bound agent rejects the token immediately and removes its hash.
	_ = srv.archiveAgentByID(context.Background(), agent.ID, "archive_mcp")
	status, body = postAgentMCPRaw(t, http.DefaultClient, endpoint, token)
	if status != http.StatusUnauthorized {
		t.Fatalf("archived agent token = %d %s, want 401", status, body)
	}
	if _, ok := srv.agentMCPTokens.resolve(token); ok {
		t.Fatal("archived agent token still resolved")
	}

	// Deleting an agent revokes its token.
	deletable := createTestAgent(t, srv, map[string]any{
		"requestId": "agent_mcp_delete",
		"config":    map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	launchesMu.Lock()
	deleteLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	_, deleteToken := testAgentMCPInjectedConfig(t, deleteLaunch)
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, deleteToken); status != http.StatusOK {
		t.Fatalf("deletable agent token = %d %s, want 200", status, body)
	}
	rawDelete, _ := json.Marshal(map[string]any{"type": "delete_agent_request", "requestId": "delete_mcp", "agentId": deletable.ID})
	srv.handleDeleteAgent(context.Background(), &recordingSink{}, rawDelete)
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, deleteToken); status != http.StatusUnauthorized {
		t.Fatalf("deleted agent token = %d %s, want 401", status, body)
	}
	if _, ok := srv.agentMCPTokens.resolve(deleteToken); ok {
		t.Fatal("deleted agent token still resolved")
	}

	// Closing a runtime revokes its token; resuming mints a fresh one and invalidates the old one.
	closable := createTestAgent(t, srv, map[string]any{
		"requestId": "agent_mcp_close",
		"config":    map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	launchesMu.Lock()
	closeLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	_, originalToken := testAgentMCPInjectedConfig(t, closeLaunch)
	srv.mu.Lock()
	mp := srv.agents[closable.ID]
	srv.mu.Unlock()
	if mp == nil {
		t.Fatal("closable agent runtime missing")
	}
	if err := srv.detachAndCloseRuntime(closable.ID, mp); err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.agentMCPTokens.resolve(originalToken); ok {
		t.Fatal("closed runtime token still resolved")
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, originalToken); status != http.StatusUnauthorized {
		t.Fatalf("closed runtime token = %d %s, want 401", status, body)
	}
	resumeRecord, err := srv.store.GetAgent(closable.ID)
	if err != nil || resumeRecord == nil {
		t.Fatalf("resume record: %+v %v", resumeRecord, err)
	}
	if _, err := srv.startOrGetPiAgent(*resumeRecord); err != nil {
		t.Fatal(err)
	}
	launchesMu.Lock()
	resumedLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	_, resumedToken := testAgentMCPInjectedConfig(t, resumedLaunch)
	if resumedToken == originalToken {
		t.Fatal("resumed runtime reused the revoked capability token")
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, originalToken); status != http.StatusUnauthorized {
		t.Fatalf("old token after resume = %d %s, want 401", status, body)
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, resumedToken); status != http.StatusOK {
		t.Fatalf("resumed token = %d %s, want 200", status, body)
	}

	// A token issued for a stored-but-not-running agent fails active-agent validation.
	inactive := store.AgentRecord{ID: "agt_inactive", Provider: "mock", Cwd: t.TempDir()}
	if err := srv.store.UpsertAgent(inactive); err != nil {
		t.Fatal(err)
	}
	inactiveToken, err := srv.issueAgentMCPToken(inactive.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, inactiveToken); status != http.StatusUnauthorized {
		t.Fatalf("inactive agent token = %d %s, want 401", status, body)
	}
	if _, ok := srv.agentMCPTokens.resolve(inactiveToken); ok {
		t.Fatal("inactive agent token was not cleaned up")
	}
}

func TestAgentMCPEndpointOwnerFallbacksAndPasswordThrottling(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, "owner-secret")
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	owner := newOwnerTestServer(t, srv)
	endpoint := ts.URL + "/_internal/mcp/agents"

	// Local IPC without an Authorization header is the owner.
	ownerTools, err := listAgentMCPToolsWithClient(t, "http://localhost/_internal/mcp/agents", owner.httpClient())
	if err != nil {
		t.Fatalf("local IPC owner MCP connect: %v", err)
	}
	ownerHave := map[string]bool{}
	for _, name := range ownerTools {
		ownerHave[name] = true
	}
	if !ownerHave["list_hosts"] || !ownerHave["create_schedule"] || !ownerHave["update_agent"] {
		t.Fatalf("local IPC owner tools = %v", ownerTools)
	}
	// Local IPC with a bearer header is authenticated by that header, not by ownership.
	badOwnerReq, _ := http.NewRequest(http.MethodPost, "http://localhost/_internal/mcp/agents", strings.NewReader(testAgentMCPInitializeBody))
	badOwnerReq.Header.Set("Content-Type", "application/json")
	badOwnerReq.Header.Set("Authorization", "Bearer wrong-token")
	badOwnerResp, err := owner.httpClient().Do(badOwnerReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = badOwnerResp.Body.Close()
	if badOwnerResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("local IPC with bad bearer = %d, want 401", badOwnerResp.StatusCode)
	}

	// The daemon password authenticates as owner over TCP.
	passwordTools, err := listMCPToolsAt(t, endpoint, "owner-secret")
	if err != nil {
		t.Fatalf("password owner MCP connect: %v", err)
	}
	passwordHave := map[string]bool{}
	for _, name := range passwordTools {
		passwordHave[name] = true
	}
	if !passwordHave["list_hosts"] || !passwordHave["create_schedule"] {
		t.Fatalf("password owner tools = %v", passwordTools)
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, "wrong-password"); status != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d %s, want 401", status, body)
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, "owner-secret"); status != http.StatusOK {
		t.Fatalf("correct password = %d %s, want 200", status, body)
	}

	// Password verification shares the daemon limiter and reports throttling as 429.
	srv.passwords.limiter = newPasswordAttemptLimiter(passwordLimiterOptions{
		maxConcurrent: passwordIntPtr(1),
		maxQueued:     passwordIntPtr(0),
		sleep:         func(int64) {},
	})
	started := make(chan struct{})
	release := make(chan struct{})
	srv.passwords.comparePassword = func(candidate, hash string) bool {
		if candidate == "slow-wrong" {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			return false
		}
		return store.VerifyDaemonPassword(hash, candidate)
	}
	firstDone := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(testAgentMCPInitializeBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer slow-wrong")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			firstDone <- 0
			return
		}
		_ = resp.Body.Close()
		firstDone <- resp.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first password verification never started")
	}
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, "owner-secret"); status != http.StatusTooManyRequests {
		t.Fatalf("throttled agent MCP password = %d %s, want 429", status, body)
	}
	close(release)
	select {
	case code := <-firstDone:
		if code != http.StatusUnauthorized {
			t.Fatalf("slow wrong password = %d, want 401", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first password verification never finished")
	}
}

func TestAgentMCPLaunchSkipsToolLessAndDisabledInjection(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	parsed, _ := url.Parse(ts.URL)
	srv.mu.Lock()
	srv.listenAddr = parsed.Host
	srv.mu.Unlock()
	var launchesMu sync.Mutex
	var launches []providers.LaunchConfig
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launchesMu.Lock()
		launches = append(launches, cfg)
		launchesMu.Unlock()
		return providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), nil
	}

	// A toolless agent (the Chief archiver) must not receive MCP servers or a token.
	toolless := store.AgentRecord{
		ID: "agt_toolless", Provider: "mock", Cwd: t.TempDir(),
		Labels: map[string]string{agentlabels.ChiefNoToolsLabel: "true", agentlabels.ChiefEphemeralSessionLabel: "true"},
	}
	if _, err := srv.startOrGetPiAgent(toolless); err != nil {
		t.Fatal(err)
	}
	launchesMu.Lock()
	toollessLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	if len(toollessLaunch.MCPServers) != 0 {
		t.Fatalf("toolless launch MCP servers = %+v", toollessLaunch.MCPServers)
	}
	if _, ok := srv.agentMCPTokens.resolveByAgent(toolless.ID); ok {
		t.Fatal("toolless agent received a capability token")
	}
	srv.discardCreatedAgent(nil, toolless.ID)

	// mcp.injectIntoAgents=false leaves the launch alone.
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{
		"mcp": map[string]any{"enabled": true, "injectIntoAgents": false},
	}); err != nil {
		t.Fatal(err)
	}
	agent := createTestAgent(t, srv, map[string]any{
		"requestId": "agent_mcp_no_inject",
		"config":    map[string]any{"provider": "mock", "cwd": t.TempDir()},
	})
	launchesMu.Lock()
	noInjectLaunch := launches[len(launches)-1]
	launchesMu.Unlock()
	if _, ok := noInjectLaunch.MCPServers["byspace"]; ok {
		t.Fatalf("injection-disabled launch injected byspace MCP server: %+v", noInjectLaunch.MCPServers)
	}
	if _, ok := srv.agentMCPTokens.resolveByAgent(agent.ID); ok {
		t.Fatal("injection-disabled agent received a capability token")
	}

	// mcp.enabled=false disables the internal endpoint after authentication.
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{
		"mcp": map[string]any{"enabled": false, "injectIntoAgents": true},
	}); err != nil {
		t.Fatal(err)
	}
	endpoint := ts.URL + "/_internal/mcp/agents"
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, ""); status != http.StatusUnauthorized {
		t.Fatalf("disabled endpoint unauthenticated = %d %s, want 401", status, body)
	}
	pw := "owner-secret"
	setDaemonPassword(t, srv, pw)
	if status, body := postAgentMCPRaw(t, http.DefaultClient, endpoint, pw); status != http.StatusNotFound {
		t.Fatalf("disabled endpoint authenticated = %d %s, want 404", status, body)
	}
}

func TestAgentMCPEndpointLegacyRouteAndMethodHandling(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	// Legacy /mcp/agents must not serve the internal endpoint.
	resp, err := http.Post(ts.URL+"/mcp/agents", "application/json", strings.NewReader(testAgentMCPInitializeBody))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("legacy /mcp/agents = %d, want 404", resp.StatusCode)
	}
	// Non-POST requests authenticate first and then report the JSON-RPC method error.
	resp, err = http.Get(ts.URL + "/_internal/mcp/agents")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET agent MCP = %d, want 401", resp.StatusCode)
	}
	setDaemonPassword(t, srv, "owner-secret")
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/_internal/mcp/agents", nil)
	req.Header.Set("Authorization", "Bearer owner-secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(string(body), "Method not allowed") {
		t.Fatalf("authenticated GET agent MCP = %d %s, want 405 JSON-RPC error", resp.StatusCode, body)
	}
}
