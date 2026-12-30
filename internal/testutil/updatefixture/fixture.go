// Package updatefixture builds and caches real disposable standalone executables
// for self-update verification tests without touching host installations or networks.
package updatefixture

import (
	"bytes"
	"debug/buildinfo"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

type buildKey struct {
	kind    string
	version string
	goos    string
	goarch  string
}

var (
	cacheMu sync.Mutex
	cache   = make(map[buildKey][]byte)
)

// ExecutableName returns the platform filename for a standalone BySpace executable.
func ExecutableName() string {
	if runtime.GOOS == "windows" {
		return "byspace.exe"
	}
	return "byspace"
}

// BySpaceBinary compiles the repository's real standalone executable with main.version set
// to version for the current host OS and architecture. Results are cached per version.
func BySpaceBinary(t *testing.T, version string) []byte {
	t.Helper()
	return BySpaceBinaryFor(t, version, runtime.GOOS, runtime.GOARCH)
}

// BySpaceBinaryFor compiles a real standalone executable carrying github.com/ByteTrue/byspace
// build metadata for goos/goarch. For the host OS/architecture it builds the repository's full
// root executable; for foreign cross-targets (used to verify static OS/architecture headers and
// Go build metadata) it builds a minimal stdlib-only executable with the same module identity so
// cold cross-target builds stay fast.
func BySpaceBinaryFor(t *testing.T, version, goos, goarch string) []byte {
	t.Helper()
	key := buildKey{kind: "byspace", version: version, goos: goos, goarch: goarch}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cached, ok := cache[key]; ok {
		return bytes.Clone(cached)
	}

	dir, err := os.MkdirTemp("", "byspace-updatefixture-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	out := filepath.Join(dir, "byspace")
	if goos == "windows" {
		out += ".exe"
	}

	buildDir := repoRoot(t)
	if goos != runtime.GOOS || goarch != runtime.GOARCH {
		srcDir := filepath.Join(dir, "src")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		goMod := "module github.com/ByteTrue/byspace\n\ngo 1.24\n"
		mainGo := "package main\n\nimport \"fmt\"\n\nvar version = \"dev\"\n\nfunc main() { fmt.Println(version) }\n"
		if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte(goMod), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(mainGo), 0o600); err != nil {
			t.Fatal(err)
		}
		buildDir = srcDir
	}

	cmd := proc.Command(
		"go", "build",
		"-trimpath",
		"-ldflags", "-s -w -X main.version="+version,
		"-o", out,
		".",
	)
	cmd.Dir = buildDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build byspace %s (%s/%s): %v\n%s", version, goos, goarch, err, output)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cache[key] = data
	return bytes.Clone(data)
}

// WrongProductBinary compiles a legitimate native Go executable for the current host OS and
// architecture that prints version on `version` (and touches BYSPACE_WRONG_PRODUCT_MARKER if
// executed), but belongs to a non-BySpace Go module.
func WrongProductBinary(t *testing.T, version string) []byte {
	t.Helper()
	key := buildKey{kind: "wrong-product", version: version, goos: runtime.GOOS, goarch: runtime.GOARCH}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if cached, ok := cache[key]; ok {
		return bytes.Clone(cached)
	}

	dir, err := os.MkdirTemp("", "byspace-wrong-product-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	goMod := "module example.invalid/not-byspace\n\ngo 1.24\n"
	mainGo := `package main

import (
	"fmt"
	"os"
)

var version = "0.0.0"

func main() {
	if marker := os.Getenv("BYSPACE_WRONG_PRODUCT_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("executed"), 0o600)
	}
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(version)
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(mainGo), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "other")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	cmd := proc.Command(
		"go", "build",
		"-p", "1",
		"-trimpath",
		"-ldflags", "-s -w -X main.version="+version,
		"-o", out,
		".",
	)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build wrong product %s: %v\n%s", version, err, output)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cache[key] = data
	return bytes.Clone(data)
}

// ProbeVersion runs exePath version in an isolated environment and returns its trimmed output.
func ProbeVersion(t *testing.T, exePath string) string {
	t.Helper()
	cmd := proc.Command(exePath, "version")
	cmd.Env = append(os.Environ(), "BYSPACE_NO_INSTALL=1", "BYSPACE_DISABLE_HOME_WORKSPACE=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("probe %s version: %v\n%s", exePath, err, out)
	}
	return strings.TrimSpace(string(out))
}

// AssertInstalledProductAndVersion verifies that exePath is a genuine standalone BySpace
// executable for the current host and actually reports wantVersion when executed.
func AssertInstalledProductAndVersion(t *testing.T, exePath, wantVersion string) {
	t.Helper()
	bi, err := buildinfo.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read buildinfo from %s: %v", exePath, err)
	}
	if bi.Main.Path != "github.com/ByteTrue/byspace" || bi.Path != "github.com/ByteTrue/byspace" {
		t.Fatalf("installed product = %q (mod %q), want github.com/ByteTrue/byspace", bi.Path, bi.Main.Path)
	}
	if got := ProbeVersion(t, exePath); got != wantVersion {
		t.Fatalf("installed executable reports version %q, want %q", got, wantVersion)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not resolve updatefixture source path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(source), "..", "..", ".."))
}
