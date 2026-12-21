package providers

import (
	"reflect"
	"testing"
)

func TestEffectiveProviderConfigsWindowsEnvironmentPrecedence(t *testing.T) {
	effective := EffectiveProviderConfigs(map[string]any{
		"claude":  map[string]any{"env": map[string]any{"Path": "base-path", "No_Proxy": "base.invalid"}},
		"derived": map[string]any{"extends": "claude", "env": map[string]any{"PATH": "derived-path", "NO_PROXY": "derived.invalid"}},
	})
	config := effective["derived"].(map[string]any)
	want := map[string]any{"PATH": "derived-path", "NO_PROXY": "derived.invalid"}
	if !reflect.DeepEqual(config["env"], want) {
		t.Fatalf("environment precedence = %#v, want %#v", config["env"], want)
	}
}
