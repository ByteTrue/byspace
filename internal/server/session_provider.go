package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// sessionProvider selects a configured client without probing or inventing a command.
// Optional clients exist only after opt-in; a filter is not itself configuration.
func (s *Server) sessionProvider(id string) (providers.ProviderSpec, error) {
	cfg := s.providerConfigFor(id)
	if cfg["enabled"] == false {
		return providers.ProviderSpec{}, fmt.Errorf("provider %q is disabled", id)
	}
	served := providers.ServedProviderIDs()
	base, _ := cfg["extends"].(string)
	if base != "" && base != "acp" && base != "omp" && base != "muse" && !served[base] {
		return providers.ProviderSpec{}, fmt.Errorf("provider %q has an unknown base %q", id, base)
	}
	if !served[id] {
		if cfg == nil {
			return providers.ProviderSpec{}, fmt.Errorf("provider %q is not configured", id)
		}
		if id != "omp" && id != "muse" {
			if base != "acp" && base != "omp" && base != "muse" && !served[base] {
				return providers.ProviderSpec{}, fmt.Errorf("provider %q has an unknown base %q", id, base)
			}
		}
	}
	spec, argv, err := providers.ProviderSpecForLaunch(id, cfg)
	if err != nil {
		return spec, err
	}
	if spec.Protocol == "acp" && (len(argv) == 0 || strings.TrimSpace(argv[0]) == "") {
		return providers.ProviderSpec{}, fmt.Errorf("provider %q needs a configured command", id)
	}
	return spec, nil
}

func (s *Server) sessionProviderIDs() []string {
	ids := providers.ServedProviderIDs()
	for id := range providersFromConfig(s.store.LoadDaemonConfig()) {
		ids[id] = true
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		spec, err := s.sessionProvider(id)
		if err == nil && supportsSessionListing(spec.Protocol) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) piHistoryOptions(provider, cwd string, limit int) (pi.HistoryOptions, error) {
	agentDir := s.historyEnvValue(provider, "PI_CODING_AGENT_DIR")
	if agentDir == "" {
		if home := s.historyUserHome(provider); home != "" {
			agentDir = filepath.Join(home, ".pi", "agent")
		}
	}
	explicit := ""
	if provider == "pi" {
		explicit = s.piSessionDir
	}
	cfg := s.providerConfigFor(provider)
	if params, ok := cfg["params"].(map[string]any); ok {
		if value, ok := params["sessionDir"].(string); ok && strings.TrimSpace(value) != "" {
			explicit = value
		}
	}
	if explicit == "" {
		explicit = s.historyEnvValue(provider, "PI_CODING_AGENT_SESSION_DIR")
	}
	if explicit == "" {
		settingsFiles := []string{}
		if cwd != "" {
			settingsFiles = append(settingsFiles, filepath.Join(cwd, ".pi", "settings.json"))
		}
		if agentDir != "" {
			settingsFiles = append(settingsFiles, filepath.Join(agentDir, "settings.json"))
		}
		for _, settings := range settingsFiles {
			raw, err := os.ReadFile(settings)
			if err != nil {
				continue
			}
			var config struct {
				SessionDir string `json:"sessionDir"`
			}
			if json.Unmarshal(raw, &config) == nil && strings.TrimSpace(config.SessionDir) != "" {
				explicit = config.SessionDir
				break
			}
		}
	}
	if explicit == "" {
		if agentDir == "" {
			return pi.HistoryOptions{}, fmt.Errorf("provider %q has no configured history directory or home", provider)
		}
		explicit = filepath.Join(agentDir, "sessions")
	}
	if !filepath.IsAbs(explicit) && cwd != "" {
		explicit = filepath.Join(cwd, explicit)
	}
	return pi.HistoryOptions{SessionDir: explicit, AgentDir: agentDir, Cwd: cwd, Limit: limit}, nil
}

// History discovery must not consult process-global defaults after the selected
// configuration removed them. Explicit profile values still override removals.
func (s *Server) historyEnvValue(provider, key string) string {
	cfg := s.providerConfigFor(provider)
	configured, _ := cfg["env"].(map[string]any)
	for name, raw := range configured {
		if sameEnvKey(name, key) {
			value, _ := raw.(string)
			return value
		}
	}
	unset, _ := cfg["unsetEnv"].([]any)
	for _, raw := range unset {
		if name, ok := raw.(string); ok && sameEnvKey(name, key) {
			return ""
		}
	}
	return envValue(s.agentEnv(store.AgentRecord{Provider: provider}), key)
}

func (s *Server) historyUserHome(provider string) string {
	if home := s.historyEnvValue(provider, "USERPROFILE"); home != "" && runtime.GOOS == "windows" {
		return home
	}
	return s.historyEnvValue(provider, "HOME")
}

func (s *Server) claudeHistoryDirectory(provider string) string {
	if root := s.historyEnvValue(provider, "CLAUDE_CONFIG_DIR"); root != "" {
		return root
	}
	if home := s.historyUserHome(provider); home != "" {
		return filepath.Join(home, ".claude")
	}
	return ""
}

func supportsSessionListing(protocol string) bool {
	switch protocol {
	case "pi-rpc", "claude-stream", "codex-rpc", "opencode-http", "msp", "acp", "omp-rpc":
		return true
	default:
		return false
	}
}
