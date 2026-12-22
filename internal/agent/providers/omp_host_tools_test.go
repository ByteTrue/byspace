package providers

import (
	"runtime"
	"strings"
	"testing"
)

func TestOMPMCPEnvironmentUsesProviderEnvironmentSemantics(t *testing.T) {
	env := ompMCPEnvironment(
		[]string{
			"ZED=last",
			"ALPHA=first",
			"BYSPACE_AGENT_ID=agent-1",
			"BYSPACE_AGENT_CREDENTIAL=secret",
			"BYSPACE_SUPERVISED=1",
		},
		map[string]string{"ALPHA": "override"},
	)
	if len(env) < 2 || env[0] != "ALPHA=override" || env[1] != "ZED=last" {
		t.Fatalf("environment is not sorted or overridden: %v", env)
	}
	if containsEnv(env, "BYSPACE_AGENT_ID=agent-1") {
		t.Fatalf("provider identity was inherited from configuration: %v", env)
	}
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "BYSPACE_AGENT_CREDENTIAL") {
			t.Fatalf("agent credential reached MCP server: %v", env)
		}
		if strings.EqualFold(key, "BYSPACE_SUPERVISED") {
			t.Fatalf("runtime control leaked to MCP server: %v", env)
		}
	}
	if runtime.GOOS == "windows" {
		caseEnv := ompMCPEnvironment([]string{"Path=C:/base"}, map[string]string{"PATH": "C:/override"})
		count := 0
		for _, entry := range caseEnv {
			key, value, _ := strings.Cut(entry, "=")
			if strings.EqualFold(key, "PATH") {
				count++
				if value != "C:/override" {
					t.Fatalf("Windows PATH override = %q", value)
				}
			}
		}
		if count != 1 {
			t.Fatalf("Windows environment kept case-duplicate PATH entries: %v", caseEnv)
		}
	}
}

func containsEnv(env []string, wanted string) bool {
	for _, entry := range env {
		if entry == wanted {
			return true
		}
	}
	return false
}
