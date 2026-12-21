package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/execres"
)

func TestProviderBinaryFileIdentityRelativeCandidate(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", ".")
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("PATHEXT", ".EXE")
	name := "byspace-catalog-fingerprint-fixture"
	filename := name
	if runtime.GOOS == "windows" {
		filename += ".exe"
	}
	if err := os.WriteFile(filename, []byte("not executable code"), 0o700); err != nil {
		t.Fatal(err)
	}
	candidates := execres.Enumerate(name)
	if len(candidates) != 1 || candidates[0] != filename {
		t.Fatalf("candidates = %v, want [%s]", candidates, filename)
	}
	// Exercise the metadata boundary directly: the old recursive entry point
	// would overflow the stack for this bare candidate, not fail a bounded test.
	first := providerBinaryFileIdentity(candidates[0])
	if !strings.HasPrefix(first, filename+":19:") {
		t.Fatalf("identity = %q, want the relative candidate's metadata", first)
	}
	if err := os.WriteFile(filename, []byte("replacement with a different size"), 0o700); err != nil {
		t.Fatal(err)
	}
	if second := providerBinaryFileIdentity(candidates[0]); second == first {
		t.Fatal("relative candidate replacement did not change its identity")
	}
}

func TestProviderCatalogRuntimeCommandSelection(t *testing.T) {
	for _, tt := range []struct {
		name       string
		provider   string
		base       string
		configured string
		env        string
		piOverride string
		piFallback string
		want       string
	}{
		{name: "codex default executable", provider: "codex", want: "codex"},
		{name: "opencode default executable", provider: "opencode", want: "opencode"},
		{name: "pi default executable", provider: "pi", want: "pi"},
		{name: "pi fallback", provider: "pi", piFallback: "fallback-pi", want: "fallback-pi"},
		{name: "pi config before fallback", provider: "pi", configured: "configured-pi", piFallback: "fallback-pi", want: "configured-pi"},
		{name: "pi environment before config", provider: "pi", configured: "configured-pi", env: "environment-pi", want: "environment-pi"},
		{name: "pi explicit before environment", provider: "pi", env: "environment-pi", piOverride: "explicit-pi", want: "explicit-pi"},
		{name: "derived pi fallback", provider: "fixture-pi", base: "pi", piFallback: "fallback-pi", want: "fallback-pi"},
		{name: "opencode legacy suffix", provider: "opencode", configured: "configured-opencode acp", want: "configured-opencode"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PI_COMMAND", "")
			t.Setenv("PI_ACP_PI_COMMAND", tt.piFallback)
			t.Setenv(strings.ToUpper(strings.ReplaceAll(tt.provider, "-", "_"))+"_COMMAND", tt.env)
			config := map[string]any{}
			if tt.base != "" {
				config["extends"] = tt.base
			}
			if tt.configured != "" {
				config["command"] = []any{tt.configured, "profile-argument"}
			}
			if got := providerCatalogRuntimeCommand(tt.provider, config, tt.piOverride); got != tt.want {
				t.Fatalf("runtime command = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProviderBinaryFileIdentityMissingCandidate(t *testing.T) {
	candidate := filepath.Join(t.TempDir(), "missing")
	if got := providerBinaryFileIdentity(candidate); got != "unstatable:"+candidate {
		t.Fatalf("identity = %q, want unstatable candidate", got)
	}
}
