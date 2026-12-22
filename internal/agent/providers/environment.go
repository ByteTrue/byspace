package providers

import (
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
)

// ProviderEnvironment removes configured ambient keys before applying provider and session
// overlays. The caller assigns BySpace identity afterwards; configuration cannot supply it.
func ProviderEnvironment(base []string, config map[string]any, overlays ...map[string]string) []string {
	merged := make(map[string]string, len(base))
	set := func(key, value string) {
		if strings.TrimSpace(key) != "" {
			merged[providerEnvironmentKey(key)] = key + "=" + value
		}
	}
	for _, entry := range base {
		if key, value, ok := strings.Cut(entry, "="); ok {
			set(key, value)
		}
	}
	for _, key := range optionStringList(config["unsetEnv"]) {
		delete(merged, providerEnvironmentKey(key))
	}
	configured, _ := config["env"].(map[string]any)
	for key, raw := range configured {
		if value, ok := raw.(string); ok {
			set(key, value)
		}
	}
	for _, overlay := range overlays {
		for key, value := range overlay {
			set(key, value)
		}
	}
	delete(merged, providerEnvironmentKey("BYSPACE_AGENT_CREDENTIAL"))
	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, merged[key])
	}
	return home.ProviderProcessEnv(home.ExternalProcessEnv(env))
}

func launchEnvironment(cfg LaunchConfig) []string {
	if cfg.Env != nil {
		return cfg.Env
	}
	return ProviderEnvironment(os.Environ(), cfg.ProviderConfig)
}

func providerEnvironmentValue(env []string, key string) string {
	if env == nil {
		env = os.Environ()
	}
	for i := len(env) - 1; i >= 0; i-- {
		name, value, ok := strings.Cut(env[i], "=")
		if ok && providerEnvironmentKey(name) == providerEnvironmentKey(key) {
			return value
		}
	}
	return ""
}

func openCodeLaunchEnvironment(resolved map[string]string) []string {
	if resolved == nil {
		return ProviderEnvironment(os.Environ(), nil)
	}
	return ProviderEnvironment(nil, nil, resolved)
}

func providerEnvironmentKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}
