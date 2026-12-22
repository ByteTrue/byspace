package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// historyUserHome reads only the resolved launch environment. A provider that removes HOME or
// USERPROFILE must not silently fall back to the daemon process's ambient home when discovering
// history (the same root guard that protects provider command resolution).
func historyUserHome(env []string) string {
	if runtime.GOOS == "windows" {
		if home := strings.TrimSpace(envValue(env, "USERPROFILE")); home != "" {
			return home
		}
	}
	return strings.TrimSpace(envValue(env, "HOME"))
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

// piHistoryOptionsFor resolves Pi's configured history root from the same effective option and
// environment layers used by launch. Configured provider options sessionDir wins, then the
// host's explicit PiSessionDir, then the provider environment, settings.json, and finally the
// configured agent directory's sessions folder.
func (s *Server) piHistoryOptionsFor(provider, cwd string, limit int) (pi.HistoryOptions, error) {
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

func (s *Server) claudeHistoryDirectoryFor(provider, cwd string) (string, error) {
	env := s.agentEnv(store.AgentRecord{Provider: provider})
	root := strings.TrimSpace(envValue(env, "CLAUDE_CONFIG_DIR"))
	home := historyUserHome(env)
	if root == "" {
		if home == "" {
			return "", fmt.Errorf("provider %q has no configured history directory or home", provider)
		}
		root = filepath.Join(home, ".claude")
	}
	return resolveHistoryConfigPath(root, cwd, home)
}
