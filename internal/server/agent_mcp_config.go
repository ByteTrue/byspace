package server

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

const (
	agentMCPServerName   = "byspace"
	agentMCPEndpointPath = "/_internal/mcp/agents"
)

var agentMCPInternalPathnames = map[string]bool{
	agentMCPEndpointPath: true,
	"/mcp/agents":        true,
}

func isInternalAgentMCPServer(server sdk.MCPServerConfig) bool {
	if server.Type != "http" && server.Type != "sse" {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(server.URL))
	if err != nil {
		return false
	}
	return agentMCPInternalPathnames[parsed.Path]
}

func hasInternalAgentMCPServer(servers map[string]sdk.MCPServerConfig) bool {
	server, ok := servers[agentMCPServerName]
	return ok && isInternalAgentMCPServer(server)
}

// stripInternalAgentMCPServer removes any internal BySpace MCP entry before a
// config is stored or launched. The runtime entry is injected per launch with
// a fresh capability token; persisting it would leak the token to disk.
func stripInternalAgentMCPServer(servers map[string]sdk.MCPServerConfig) map[string]sdk.MCPServerConfig {
	if servers == nil {
		return nil
	}
	server, ok := servers[agentMCPServerName]
	if !ok || !isInternalAgentMCPServer(server) {
		return servers
	}
	next := make(map[string]sdk.MCPServerConfig, len(servers)-1)
	for name, entry := range servers {
		if name == agentMCPServerName {
			continue
		}
		next[name] = entry
	}
	if len(next) == 0 {
		return nil
	}
	return next
}

func withRuntimeAgentMCPServer(servers map[string]sdk.MCPServerConfig, baseURL, token string) map[string]sdk.MCPServerConfig {
	stripped := stripInternalAgentMCPServer(servers)
	if strings.TrimSpace(baseURL) == "" {
		return stripped
	}
	if _, exists := stripped[agentMCPServerName]; exists {
		return stripped
	}
	next := make(map[string]sdk.MCPServerConfig, len(stripped)+1)
	for name, entry := range stripped {
		next[name] = entry
	}
	injected := sdk.MCPServerConfig{Type: "http", URL: baseURL}
	if strings.TrimSpace(token) != "" {
		injected.Headers = map[string]string{"Authorization": "Bearer " + token}
	}
	next[agentMCPServerName] = injected
	return next
}

func (s *Server) agentMCPConfig() map[string]any {
	if s == nil || s.store == nil {
		return nil
	}
	cfg := s.store.LoadDaemonConfig()
	mcp, _ := cfg["mcp"].(map[string]any)
	return mcp
}

func (s *Server) agentMCPEnabled() bool {
	mcp := s.agentMCPConfig()
	if mcp == nil {
		return true
	}
	if enabled, ok := mcp["enabled"].(bool); ok {
		return enabled
	}
	return true
}

func (s *Server) agentMCPInjectionEnabled() bool {
	mcp := s.agentMCPConfig()
	if mcp == nil {
		return true
	}
	if enabled, ok := mcp["enabled"].(bool); ok && !enabled {
		return false
	}
	if inject, ok := mcp["injectIntoAgents"].(bool); ok && !inject {
		return false
	}
	return true
}

func (s *Server) agentMCPBaseURL() string {
	if s == nil {
		return ""
	}
	addr := dialableAddr(mainListenValue(s.listenAddr))
	if addr == "" {
		return ""
	}
	return "http://" + addr + agentMCPEndpointPath
}

func (s *Server) agentLaunchMCPServers(rec store.AgentRecord, toolless bool) (map[string]sdk.MCPServerConfig, error) {
	user := stripInternalAgentMCPServer(mcpServersOf(rec))
	if rec.ID == "" {
		return user, nil
	}
	baseURL := s.agentMCPBaseURL()
	inject := s.agentMCPInjectionEnabled() && !toolless && !rec.Internal && baseURL != ""
	if inject && s.providerIsExternalOpenCodeServer(rec) {
		inject = false
	}
	if !inject {
		s.revokeAgentMCPTokenQuietly(rec.ID)
		return user, nil
	}
	if _, configured := user[agentMCPServerName]; configured {
		s.revokeAgentMCPTokenQuietly(rec.ID)
		return user, nil
	}
	token, err := s.issueAgentMCPToken(rec.ID)
	if err != nil {
		return nil, fmt.Errorf("issue agent MCP capability token: %w", err)
	}
	return withRuntimeAgentMCPServer(user, baseURL, token), nil
}

// An external OpenCode server owns its process configuration. The daemon cannot attach its
// per-session byspace MCP server there without mutating shared server state, so automatic MCP
// injection is skipped; explicit user MCP servers still follow the provider's ownership boundary.
func (s *Server) providerIsExternalOpenCodeServer(rec store.AgentRecord) bool {
	config := s.providerConfigFor(rec.Provider)
	launch := providers.LaunchConfig{
		Provider: rec.Provider, ProviderConfig: config, Cwd: rec.Cwd, HomeDir: s.homeDir,
		Env: s.agentEnvForConfig(rec, "", os.Environ(), config),
	}
	spec, command, _, err := providers.ProviderCommandForLaunch(launch)
	if err != nil || spec.Protocol != "opencode-http" {
		return false
	}
	if strings.HasPrefix(command, "http://") || strings.HasPrefix(command, "https://") {
		return true
	}
	return strings.TrimSpace(envValue(launch.Env, "OPENCODE_SERVER_URL")) != ""
}
