package server

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

const (
	mcpServerDefaultAuthBearer = true
	mcpServerDefaultAuthOAuth  = false
	mcpServerMaxPermissions    = 32
	mcpServerMaxLabelLength    = 100
	mcpServerMaxCredentials    = 200
)

type mcpServerAuthConfig struct {
	BearerTokens       *bool    `json:"bearerTokens,omitempty"`
	OAuth              *bool    `json:"oauth,omitempty"`
	DefaultPermissions []string `json:"defaultPermissions,omitempty"`
}

type mcpServerStoredConfig struct {
	Enabled          *bool                `json:"enabled,omitempty"`
	TunnelProviderID *string              `json:"tunnelProviderId,omitempty"`
	PublicURL        *string              `json:"publicUrl,omitempty"`
	Auth             *mcpServerAuthConfig `json:"auth,omitempty"`
}

type mcpServerAuth struct {
	BearerTokens       bool
	OAuth              bool
	DefaultPermissions []string
}

type mcpServerConfigPatch struct {
	Enabled             *bool
	TunnelProviderID    *string
	TunnelProviderIDSet bool
	PublicURL           *string
	PublicURLSet        bool
	Auth                *mcpServerAuthPatch
}

type mcpServerAuthPatch struct {
	BearerTokens          *bool
	OAuth                 *bool
	DefaultPermissions    []string
	DefaultPermissionsSet bool
}

type mcpServerError struct {
	Code    string
	Message string
}

func (e *mcpServerError) Error() string { return e.Message }

func newMCPServerError(code, message string) *mcpServerError {
	return &mcpServerError{Code: code, Message: message}
}

func resolveMCPServerAuth(stored *mcpServerAuthConfig) mcpServerAuth {
	auth := mcpServerAuth{
		BearerTokens:       mcpServerDefaultAuthBearer,
		OAuth:              mcpServerDefaultAuthOAuth,
		DefaultPermissions: []string{},
	}
	if stored == nil {
		return auth
	}
	if stored.BearerTokens != nil {
		auth.BearerTokens = *stored.BearerTokens
	}
	if stored.OAuth != nil {
		auth.OAuth = *stored.OAuth
	}
	if stored.DefaultPermissions != nil {
		auth.DefaultPermissions = append([]string(nil), stored.DefaultPermissions...)
	}
	return auth
}

func mcpAuthIsOpen(auth mcpServerAuth) bool {
	return !auth.BearerTokens && !auth.OAuth
}

func readMCPServerStoredConfigFromView(cfg map[string]any) mcpServerStoredConfig {
	var stored mcpServerStoredConfig
	raw, ok := cfg["mcpServer"]
	if !ok || raw == nil {
		return stored
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return stored
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return mcpServerStoredConfig{}
	}
	return stored
}

func mcpServerConfigMap(stored mcpServerStoredConfig) map[string]any {
	data, err := json.Marshal(stored)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func (s *Server) readMCPServerStoredConfig() mcpServerStoredConfig {
	return readMCPServerStoredConfigFromView(s.store.LoadDaemonConfig())
}

func (s *Server) mcpServerStoredConfigFromDisk() mcpServerStoredConfig {
	return readMCPServerStoredConfigFromView(s.store.LoadDaemonConfig())
}

func (s *Server) updateMCPServerStoredConfig(change func(*mcpServerStoredConfig) error) error {
	s.mcpConfigMu.Lock()
	defer s.mcpConfigMu.Unlock()
	current := s.readMCPServerStoredConfig()
	next := current
	if change != nil {
		if err := change(&next); err != nil {
			return err
		}
	}
	if _, err := s.store.SaveDaemonConfigChecked(map[string]any{"mcpServer": mcpServerConfigMap(next)}); err != nil {
		return err
	}
	return nil
}

func normalizeMCPServerPublicURL(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", newMCPServerError("invalid_config", "The public URL is not a valid URL.")
	}
	scheme := strings.ToLower(parsed.Scheme)
	hostname := strings.ToLower(parsed.Hostname())
	loopback := hostname == "127.0.0.1" || hostname == "localhost" || hostname == "::1"
	if scheme != "https" && !(scheme == "http" && loopback) {
		return "", newMCPServerError("invalid_config", "The public URL must start with https://, or http:// for localhost.")
	}
	path := parsed.Path
	if path == "/" {
		path = ""
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || path != "" || parsed.RawPath != "" {
		return "", newMCPServerError("invalid_config", "The public URL must be an origin like https://mcp.example.com, without a path.")
	}
	host := strings.ToLower(parsed.Host)
	return scheme + "://" + host, nil
}

func mcpServerConfigPublicURL(stored mcpServerStoredConfig) *string {
	if stored.PublicURL == nil {
		return nil
	}
	normalized, err := normalizeMCPServerPublicURL(*stored.PublicURL)
	if err != nil {
		return nil
	}
	return &normalized
}

func assertMCPPermissionSubset(granted []string, holder map[string]struct{}) error {
	var missing []string
	seen := map[string]struct{}{}
	for _, permission := range granted {
		if _, duplicate := seen[permission]; duplicate {
			continue
		}
		seen[permission] = struct{}{}
		if _, ok := holder[permission]; !ok {
			missing = append(missing, permission)
		}
	}
	if len(missing) > 0 {
		return newMCPServerError("permission_denied", fmt.Sprintf("You cannot grant permissions you do not hold: %s.", strings.Join(missing, ", ")))
	}
	return nil
}

func dedupePermissions(permissions []string) []string {
	out := make([]string, 0, len(permissions))
	seen := map[string]struct{}{}
	for _, permission := range permissions {
		if _, ok := seen[permission]; ok {
			continue
		}
		seen[permission] = struct{}{}
		out = append(out, permission)
	}
	return out
}

func mcpServerWidensExposure(current, next mcpServerStoredConfig) bool {
	if current.Enabled == nil || !*current.Enabled {
		return true
	}
	if next.TunnelProviderID != nil && (current.TunnelProviderID == nil || *next.TunnelProviderID != *current.TunnelProviderID) {
		return true
	}
	return next.PublicURL != nil && (current.PublicURL == nil || *next.PublicURL != *current.PublicURL)
}

func mcpServerExposesDefaultPermissions(current, next mcpServerStoredConfig) bool {
	if next.Enabled == nil || !*next.Enabled {
		return false
	}
	nextAuth := resolveMCPServerAuth(next.Auth)
	if !mcpAuthIsOpen(nextAuth) {
		return false
	}
	if !mcpAuthIsOpen(resolveMCPServerAuth(current.Auth)) {
		return true
	}
	return mcpServerWidensExposure(current, next)
}

func (s *Server) configureMCPServer(patch mcpServerConfigPatch, grantor []string) (map[string]any, error) {
	granted := map[string]struct{}{}
	for _, permission := range grantor {
		granted[permission] = struct{}{}
	}
	if patch.Enabled != nil || patch.TunnelProviderIDSet || patch.PublicURLSet {
		if _, ok := granted["tunnel.manage"]; !ok {
			return nil, newMCPServerError("permission_denied", "You do not have permission to change MCP Server network settings.")
		}
	}
	if patch.Auth != nil {
		if _, ok := granted["access.manage"]; !ok {
			return nil, newMCPServerError("permission_denied", "You do not have permission to change MCP Server authentication settings.")
		}
		if patch.Auth.DefaultPermissionsSet {
			if err := assertMCPPermissionSubset(patch.Auth.DefaultPermissions, granted); err != nil {
				return nil, err
			}
		}
	}
	var normalizedPublicURL *string
	if patch.PublicURLSet && patch.PublicURL != nil {
		normalized, err := normalizeMCPServerPublicURL(*patch.PublicURL)
		if err != nil {
			return nil, err
		}
		normalizedPublicURL = &normalized
	}
	err := s.updateMCPServerStoredConfig(func(current *mcpServerStoredConfig) error {
		next := *current
		if patch.Enabled != nil {
			value := *patch.Enabled
			next.Enabled = &value
		}
		if patch.TunnelProviderIDSet {
			if patch.TunnelProviderID == nil {
				next.TunnelProviderID = nil
			} else {
				value := *patch.TunnelProviderID
				next.TunnelProviderID = &value
			}
		}
		if patch.PublicURLSet {
			if patch.PublicURL == nil {
				next.PublicURL = nil
			} else {
				next.PublicURL = normalizedPublicURL
			}
		}
		if patch.Auth != nil {
			auth := mcpServerAuthConfig{}
			if current.Auth != nil {
				auth = *current.Auth
				if current.Auth.BearerTokens != nil {
					v := *current.Auth.BearerTokens
					auth.BearerTokens = &v
				}
				if current.Auth.OAuth != nil {
					v := *current.Auth.OAuth
					auth.OAuth = &v
				}
				auth.DefaultPermissions = append([]string(nil), current.Auth.DefaultPermissions...)
			}
			if patch.Auth.BearerTokens != nil {
				v := *patch.Auth.BearerTokens
				auth.BearerTokens = &v
			}
			if patch.Auth.OAuth != nil {
				v := *patch.Auth.OAuth
				auth.OAuth = &v
			}
			if patch.Auth.DefaultPermissionsSet {
				auth.DefaultPermissions = dedupePermissions(patch.Auth.DefaultPermissions)
			}
			next.Auth = &auth
		}
		if next.TunnelProviderID != nil && strings.TrimSpace(*next.TunnelProviderID) != "" && mcpAuthIsOpen(resolveMCPServerAuth(next.Auth)) {
			return newMCPServerError("invalid_config", "Keep Bearer tokens or OAuth on while a tunnel is set.")
		}
		if mcpServerExposesDefaultPermissions(*current, next) {
			if err := assertMCPPermissionSubset(resolveMCPServerAuth(next.Auth).DefaultPermissions, granted); err != nil {
				return err
			}
		}
		*current = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	if s.mcpServer != nil {
		if err := s.mcpServer.apply(); err != nil {
			return nil, err
		}
	}
	return s.mcpServerStatusPayload(), nil
}

func parseMCPServerConfigurePatch(raw json.RawMessage) (mcpServerConfigPatch, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return mcpServerConfigPatch{}, newMCPServerError("invalid_config", "Invalid MCP Server configuration.")
	}
	var patch mcpServerConfigPatch
	if value, ok := body["enabled"]; ok {
		var enabled bool
		if err := json.Unmarshal(value, &enabled); err != nil {
			return patch, newMCPServerError("invalid_config", "enabled must be a boolean.")
		}
		patch.Enabled = &enabled
	}
	if value, ok := body["tunnelProviderId"]; ok {
		patch.TunnelProviderIDSet = true
		if string(value) != "null" {
			var providerID string
			if err := json.Unmarshal(value, &providerID); err != nil || strings.TrimSpace(providerID) == "" || len(providerID) > 256 {
				return patch, newMCPServerError("invalid_config", "tunnelProviderId must be a non-empty string or null.")
			}
			patch.TunnelProviderID = &providerID
		}
	}
	if value, ok := body["publicUrl"]; ok {
		patch.PublicURLSet = true
		if string(value) != "null" {
			var publicURL string
			if err := json.Unmarshal(value, &publicURL); err != nil || publicURL == "" || len(publicURL) > 2048 {
				return patch, newMCPServerError("invalid_config", "publicUrl must be a non-empty URL or null.")
			}
			patch.PublicURL = &publicURL
		}
	}
	if value, ok := body["auth"]; ok && string(value) != "null" {
		var authBody map[string]json.RawMessage
		if err := json.Unmarshal(value, &authBody); err != nil {
			return patch, newMCPServerError("invalid_config", "auth must be an object.")
		}
		authPatch := &mcpServerAuthPatch{}
		if rawBool, ok := authBody["bearerTokens"]; ok {
			var v bool
			if err := json.Unmarshal(rawBool, &v); err != nil {
				return patch, newMCPServerError("invalid_config", "bearerTokens must be a boolean.")
			}
			authPatch.BearerTokens = &v
		}
		if rawBool, ok := authBody["oauth"]; ok {
			var v bool
			if err := json.Unmarshal(rawBool, &v); err != nil {
				return patch, newMCPServerError("invalid_config", "oauth must be a boolean.")
			}
			authPatch.OAuth = &v
		}
		if rawPerms, ok := authBody["defaultPermissions"]; ok {
			var perms []string
			if err := json.Unmarshal(rawPerms, &perms); err != nil || len(perms) > mcpServerMaxPermissions {
				return patch, newMCPServerError("invalid_config", "defaultPermissions must be at most 32 permissions.")
			}
			authPatch.DefaultPermissions = perms
			authPatch.DefaultPermissionsSet = true
		}
		patch.Auth = authPatch
	}
	return patch, nil
}
