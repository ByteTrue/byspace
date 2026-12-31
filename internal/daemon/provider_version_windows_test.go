package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsProviderMetadata(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "pi.cmd")
	if err := os.WriteFile(shim, nil, 0600); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(dir, "node_modules", "@earendil-works", "pi-coding-agent")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"name":"other","version":"1.0.0"}`, `{"name":"@earendil-works/pi-coding-agent","version":"not a version"}`} {
		if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if v := installedFileVersion("pi", shim); v != "" {
			t.Fatalf("unexpected %q", v)
		}
	}
	// Read a Windows system binary's version resource without running it.
	if v := installedFileVersion("antigravity", filepath.Join(os.Getenv("SystemRoot"), "System32", "where.exe")); v == "" {
		t.Fatal("missing PE version")
	}
}
