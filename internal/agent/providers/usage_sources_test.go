package providers

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAccountUsageFamilyDoesNotInferAntigravityFromACP(t *testing.T) {
	for _, test := range []struct {
		provider, base, want string
	}{
		{"agy", "acp", "antigravity"},
		{"antigravity", "acp", "antigravity"},
		{"work-agy", "agy", "antigravity"},
		{"work-agy", "antigravity", "antigravity"},
		{"claude", "", "claude"},
		{"codex", "", "codex"},
		{"omp", "", "omp"},
		{"muse", "", "muse"},
		{"work-claude", "claude", "claude"},
		{"work-codex", "codex", "codex"},
		{"work-omp", "omp", "omp"},
		{"work-muse", "muse", "muse"},
		{"other-acp", "acp", ""},
		{"work-agy", "acp", ""},
		{"agy", "claude", ""},
		{"antigravity", "codex", ""},
		{"omp", "claude", ""},
		{"muse", "codex", ""},
		{"omp", "acp", ""},
		{"muse", "acp", ""},
	} {
		t.Run(test.provider+"-"+test.base, func(t *testing.T) {
			cfg := map[string]any{"extends": test.base}
			if got := AccountUsageFamily(test.provider, cfg); got != test.want {
				t.Fatalf("family = %q, want %q", got, test.want)
			}
			if test.want != "" {
				return
			}
			marker := filepath.Join(t.TempDir(), "dispatched")
			cfg["command"] = []any{os.Args[0], "-test.run=^TestUnsupportedUsageFixture$", "--", "acp"}
			_, err := FetchAccountUsageReports(t.Context(), LaunchConfig{
				Provider: test.provider, ProviderConfig: cfg,
				Env: append(os.Environ(), "BYSPACE_UNSUPPORTED_USAGE_MARKER="+marker),
			})
			if err == nil {
				t.Fatal("unsupported override must fail closed")
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("unsupported override dispatched a native command: %v", err)
			}
		})
	}
}

func TestUnsupportedUsageFixture(t *testing.T) {
	if marker := os.Getenv("BYSPACE_UNSUPPORTED_USAGE_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("dispatched"), 0600)
		os.Exit(0)
	}
}
