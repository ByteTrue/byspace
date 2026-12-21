//go:build !windows

package home

import (
	"slices"
	"testing"
)

func TestProviderProcessEnvPOSIXProxyCaseRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		base []string
		want []string
	}{
		{
			name: "lowercase only is mirrored",
			base: []string{"no_proxy=lower.invalid"},
			want: []string{"no_proxy=lower.invalid,127.0.0.1,localhost,::1", "NO_PROXY=lower.invalid,127.0.0.1,localhost,::1"},
		},
		{
			name: "each casing retains its own routing policy",
			base: []string{"NO_PROXY=upper.invalid", "no_proxy=lower.invalid"},
			want: []string{"NO_PROXY=upper.invalid,127.0.0.1,localhost,::1", "no_proxy=lower.invalid,127.0.0.1,localhost,::1"},
		},
		{
			name: "lowercase wildcard is preserved",
			base: []string{"no_proxy=*"},
			want: []string{"no_proxy=*", "NO_PROXY=*"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProviderProcessEnv(tc.base); !slices.Equal(got, tc.want) {
				t.Fatalf("environment = %v, want %v", got, tc.want)
			}
		})
	}
}
