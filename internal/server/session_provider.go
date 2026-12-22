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

func resolveHistoryConfigPath(value, cwd, home string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		if home == "" {
			return "", fmt.Errorf("cannot resolve history directory %q without a home directory", value)
		}
		if value == "~" {
			return home, nil
		}
		return filepath.Join(home, value[2:]), nil
	}
	if filepath.IsAbs(value) || strings.TrimSpace(cwd) == "" {
		return value, nil
	}
	return filepath.Join(cwd, value), nil
}

func readSessionDirSetting(settingsPath string) string {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return ""
	}
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) != nil {
		return ""
	}
	if value, ok := parsed["sessionDir"].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

// piHistoryOptions resolves Pi's configured history root from the same effective option and
// environment layers used by launch. Configured provider options sessionDir wins, then the
// host's explicit PiSessionDir, then the provider environment, settings.json, and finally the
// configured agent directory's sessions folder.
func (s *Server) piHistoryOptions(provider, cwd string, limit int) (pi.HistoryOptions, error) {
	cfg := s.providerConfigFor(provider)
	opts, err := providers.EffectiveProviderOptions(provider, cfg, nil)
	if err != nil {
		return pi.HistoryOptions{}, err
	}
	explicit := ""
	if value, ok := opts["sessionDir"].(string); ok {
		explicit = strings.TrimSpace(value)
	}
	if explicit == "" && provider == "pi" {
		explicit = strings.TrimSpace(s.piSessionDir)
	}
	env := s.agentEnv(store.AgentRecord{Provider: provider})
	home := historyUserHome(env)
	if explicit == "" {
		explicit = strings.TrimSpace(envValue(env, "PI_CODING_AGENT_SESSION_DIR"))
	}
	agentDir := strings.TrimSpace(envValue(env, "PI_CODING_AGENT_DIR"))
	if agentDir == "" && home != "" {
		agentDir = filepath.Join(home, ".pi", "agent")
	}
	if resolvedAgentDir, resolveErr := resolveHistoryConfigPath(agentDir, cwd, home); resolveErr == nil {
		agentDir = resolvedAgentDir
	}
	if explicit == "" {
		settingsFiles := []string{}
		if strings.TrimSpace(cwd) != "" {
			settingsFiles = append(settingsFiles, filepath.Join(cwd, ".pi", "settings.json"))
		}
		if agentDir != "" {
			settingsFiles = append(settingsFiles, filepath.Join(agentDir, "settings.json"))
		}
		for _, settingsPath := range settingsFiles {
			if configured := readSessionDirSetting(settingsPath); configured != "" {
				explicit = configured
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
	resolved, err := resolveHistoryConfigPath(explicit, cwd, home)
	if err != nil {
		return pi.HistoryOptions{}, err
	}
	return pi.HistoryOptions{SessionDir: resolved, AgentDir: agentDir, Cwd: cwd, Limit: limit}, nil
}

// The resolved environment is authoritative; a removed home is not permission
// to ask os.UserHomeDir for the daemon process's ambient home again.
func historyUserHome(env []string) string {
	if home := envValue(env, "USERPROFILE"); home != "" && runtime.GOOS == "windows" {
		return home
	}
	return envValue(env, "HOME")
}

func (s *Server) claudeHistoryDirectory(provider string) string {
	env := s.agentEnv(store.AgentRecord{Provider: provider})
	if root := envValue(env, "CLAUDE_CONFIG_DIR"); root != "" {
		return root
	}
	if home := historyUserHome(env); home != "" {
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
