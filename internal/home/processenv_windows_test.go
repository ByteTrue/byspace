package home

import (
	"slices"
	"strings"
	"testing"
)

func TestProviderProcessEnvWindowsCaseRules(t *testing.T) {
	env := ProviderProcessEnv([]string{
		"Path=C:\\fixture", "NO_PROXY=old.invalid", "No_Proxy=chosen.invalid",
		"Http_Proxy=http://127.0.0.1:12345", "claudecode=fixture-parent", "byspace_node_env=fixture-runtime",
		"byspace_agent_id=fixture-agent",
	})
	for _, want := range []string{"Path=C:\\fixture", "No_Proxy=chosen.invalid,127.0.0.1,localhost,::1", "Http_Proxy=http://127.0.0.1:12345", "BYSPACE_AGENT_ID=fixture-agent"} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %q in %v", want, env)
		}
	}
	noProxyCount := 0
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "NO_PROXY") {
			noProxyCount++
		}
		if strings.EqualFold(key, "CLAUDECODE") || strings.EqualFold(key, "BYSPACE_NODE_ENV") {
			t.Errorf("runtime-local key leaked: %s", key)
		}
	}
	if noProxyCount != 1 {
		t.Fatalf("NO_PROXY aliases = %d, want one", noProxyCount)
	}
}
