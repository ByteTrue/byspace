package providers

import (
	"fmt"
	"testing"
)

func TestResolveModelIdentityPreservesNativeModelNamespace(t *testing.T) {
	for _, tc := range []struct{ provider, combined, wantProvider, wantModel string }{
		{"omp", "fixture/vendor/model", "fixture", "vendor/model"},
		{"pi", "fixture/vendor/model", "fixture", "vendor/model"},
		{"muse", "fixture/vendor/model", "fixture", "vendor/model"},
		{"opencode", "fixture/vendor/model", "fixture", "vendor/model"},
		{"codex", "openai/vendor/model", "openai", "vendor/model"},
		{"codex", "magpie/vendor/model", "magpie", "vendor/model"},
		{"codex", "vendor/model", "", "vendor/model"},
		{"claude", "vendor/model", "anthropic", "vendor/model"},
		{"goose", "vendor/model", "goose", "vendor/model"},
	} {
		t.Run(fmt.Sprintf("%s/%s", tc.provider, tc.combined), func(t *testing.T) {
			provider, model, err := GetProviderSpec(tc.provider).ResolveModelIdentity(tc.combined, nil)
			if err != nil || provider != tc.wantProvider || model != tc.wantModel {
				t.Fatalf("identity=%q/%q error=%v, want %q/%q", provider, model, err, tc.wantProvider, tc.wantModel)
			}
		})
	}
	spec := ResolveProviderSpecWithConfig("custom-omp", map[string]any{"extends": "omp"})
	provider, model, err := spec.ResolveModelIdentity("fixture/vendor/model", nil)
	if err != nil || provider != "fixture" || model != "vendor/model" {
		t.Fatalf("custom OMP identity=%q/%q error=%v", provider, model, err)
	}
}

func TestResolveModelIdentityLetsCodexConfigChooseBareModelProvider(t *testing.T) {
	provider, model, err := GetProviderSpec("codex").ResolveModelIdentity("gsmagpie/deepseek/deepseek-flash", nil)
	if err != nil {
		t.Fatal(err)
	}
	if provider != "" || model != "gsmagpie/deepseek/deepseek-flash" {
		t.Fatalf("provider=%q model=%q", provider, model)
	}
	provider, model, err = GetProviderSpec("codex").ResolveModelIdentity("magpie/gsmagpie/deepseek/deepseek-flash", nil)
	if err != nil || provider != "magpie" || model != "gsmagpie/deepseek/deepseek-flash" {
		t.Fatalf("explicit provider=%q model=%q err=%v", provider, model, err)
	}
}
