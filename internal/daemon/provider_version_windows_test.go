package daemon

import (
	"os"
	"path/filepath"
	"strings"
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

func TestWindowsPiManagedMetadata(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const marker = "install/current-version"
	const pkg = "node_modules/@earendil-works/pi-coding-agent/package.json"
	const release = "install/releases/1.2.3/" + pkg
	const manifest = `{"name":"@earendil-works/pi-coding-agent","version":"1.2.3"}`
	write("bin/pi.cmd", "")
	check := func(want string) {
		t.Helper()
		if got := installedFileVersion("pi", filepath.Join(dir, "bin", "pi.cmd")); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	write(marker, "1.2.3\r\n")
	write(release, manifest)
	check("")
	write("bin/pi-launcher.js", "")
	check("1.2.3")
	for _, bad := range []string{"../1.2.3", "1.2.3/other", "1.2.3\n1.2.3", "1.2.4", strings.Repeat(" ", 128) + "1.2.3"} {
		write(marker, bad)
		check("")
	}
	write(marker, "1.2.3")
	for _, bad := range []string{strings.Replace(manifest, "1.2.3", "1.2.4", 1), strings.Replace(manifest, "pi-coding-agent", "other", 1), strings.Repeat(" ", 65536) + manifest} {
		write(release, bad)
		check("")
	}
	write("bin/"+pkg, manifest)
	check("1.2.3")
}

func TestWindowsNpmManifestVersion(t *testing.T) {
	const codex = "@openai/codex"
	const opencode = "@opencode/cli"
	for _, tc := range []struct{ pkg, data, want string }{
		{codex, `{"name":"@openai/codex","version":"0.180.0"}`, "0.180.0"},
		{opencode, `{"name":"@opencode/cli","version":"2.7.0"}`, "2.7.0"},
		{opencode, `{"name":"@openai/codex","version":"0.180.0"}`, ""},
		{codex, `{"name":"@openai/codex","version":"latest"}`, ""},
		{codex, `{"name":"@openai/codex","version":"0.180.0-` + strings.Repeat("a", 64) + `"}`, ""},
		{opencode, `{"name":"@opencode/cli"`, ""},
	} {
		if got := manifestVersion([]byte(tc.data), tc.pkg); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.pkg, got, tc.want)
		}
	}
}
