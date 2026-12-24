package proc

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	// The guard reads production files for every target OS, so require golang.org/x/sys even on
	// hosts whose own build tags do not import it.
	_ "golang.org/x/sys/cpu"
)

// legacyOSSkipFiles holds existing non-platform *_test.go files that guard individual assertions
// on runtime.GOOS. New test files must use platform suffixes (*_windows_test.go, *_unix_test.go,
// etc.) or explicit adapters instead of conditional OS skips.
var legacyOSSkipFiles = map[string]bool{
	"internal/agent/imageout/materialize_test.go":             true,
	"internal/agent/jsonl/graceful_test.go":                   true,
	"internal/agent/jsonl/process_test.go":                    true,
	"internal/agent/jsonl/procgroup_test.go":                  true,
	"internal/agent/pi/compact_test.go":                       true,
	"internal/agent/pi/pi_test.go":                            true,
	"internal/agent/providers/acp_catalog_snapshot_test.go":   true,
	"internal/agent/providers/acp_terminal_test.go":           true,
	"internal/agent/providers/claudeproject_test.go":          true,
	"internal/agent/providers/diagnostic_test.go":             true,
	"internal/agent/providers/provider_command_test.go":       true,
	"internal/agent/providers/providers_test.go":              true,
	"internal/agent/providers/snapshot_custom_status_test.go": true,
	"internal/cli/agent_credential_test.go":                   true,
	"internal/cli/cli_test.go":                                true,
	"internal/daemon/listen_test.go":                          true,
	"internal/execres/find_test.go":                           true,
	"internal/gitdiff/gitdiff_test.go":                        true,
	"internal/naming/generator_test.go":                       true,
	"internal/pathutil/equivalence_test.go":                   true,
	"internal/selfupdate/selfupdate_test.go":                  true,
	"internal/server/agent_credentials_test.go":               true,
	"internal/server/child_cwd_test.go":                       true,
	"internal/server/cli_credential_test.go":                  true,
	"internal/server/pr_status_test.go":                       true,
	"internal/server/provider_catalog_refresh_test.go":        true,
	"internal/server/provider_catalog_test.go":                true,
	"internal/server/relay_client_lifecycle_test.go":          true,
	"internal/server/script_ports2_test.go":                   true,
	"internal/server/server_test.go":                          true,
	"internal/server/setup_cancel_test.go":                    true,
	"internal/server/stream_conformance_test.go":              true,
	"internal/server/stream_frame_rate_test.go":               true,
	"internal/server/workspace_archive_safety_test.go":        true,
	"internal/terminal/shells_test.go":                        true,
	"internal/terminal/terminal_test.go":                      true,
	"internal/workspace/checkdetails_failed_jobs_test.go":     true,
	"internal/workspace/checkdetails_test.go":                 true,
	"internal/workspace/forge_search_test.go":                 true,
	"internal/workspace/github_host_test.go":                  true,
	"internal/workspace/gitlab_checks_test.go":                true,
	"internal/workspace/merge_readiness_test.go":              true,
	"internal/workspace/shell_invocation_test.go":             true,
	"internal/workspace/timeline_test.go":                     true,
}

func isPlatformTestFile(base string) bool {
	for _, suffix := range []string{"_windows_test.go", "_darwin_test.go", "_linux_test.go", "_unix_test.go", "_other_test.go"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	return false
}

func TestNoNewConditionalOSSkipsInGoTests(t *testing.T) {
	root := filepath.Clean("../..")
	fset := token.NewFileSet()
	var violations []string

	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return walkErr
		}
		if isPlatformTestFile(filepath.Base(path)) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if legacyOSSkipFiles[rel] {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(n ast.Node) bool {
			ifStmt, ok := n.(*ast.IfStmt)
			if !ok || !mentionsRuntimeGOOS(ifStmt.Cond) || !startsWithReturnOrSkip(ifStmt.Body) {
				return true
			}
			pos := fset.Position(ifStmt.Pos())
			violations = append(violations, rel+":"+itoa(pos.Line)+" skips based on runtime.GOOS in a non-platform *_test.go file")
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Fatalf("conditional runtime.GOOS skips belong in platform-suffixed *_test.go files:\n%s", strings.Join(violations, "\n"))
	}
}

// TestNoGlobalHookOverridesInDesktopTests guards against monkey-patching package-level func vars
// in internal/selfupdate, internal/tray and internal/proc tests; inject port/adapter structs
// instead (docs/testing.md).
func TestNoGlobalHookOverridesInDesktopTests(t *testing.T) {
	root := filepath.Clean("../..")
	fset := token.NewFileSet()
	var violations []string

	for _, pkgDir := range []string{"internal/selfupdate", "internal/tray", "internal/proc"} {
		funcVarNames, err := productionFunctionVars(filepath.Join(root, pkgDir))
		if err != nil {
			t.Fatal(err)
		}
		funcVars := make(map[string]bool, len(funcVarNames))
		for _, name := range funcVarNames {
			funcVars[name] = true
		}
		absDir := filepath.Join(root, pkgDir)
		entries, err := os.ReadDir(absDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(absDir, entry.Name())
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				t.Fatalf("%s: %v", path, parseErr)
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			ast.Inspect(file, func(n ast.Node) bool {
				assign, ok := n.(*ast.AssignStmt)
				if !ok {
					return true
				}
				for _, lhs := range assign.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && funcVars[id.Name] {
						pos := fset.Position(id.Pos())
						violations = append(violations, rel+":"+itoa(pos.Line)+" reassigns package-level func var "+id.Name)
					}
				}
				return true
			})
		}
	}
	if len(violations) > 0 {
		t.Fatalf("monkey-patching package-level func vars violates docs/testing.md:\n%s", strings.Join(violations, "\n"))
	}
}

func TestPackageFunctionVarsUsesGoSemantics(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   []string
	}{
		{
			name:   "string literal",
			source: "package p\nvar name = \"x\"\n",
		},
		{
			name:   "identifier constant",
			source: "package p\nconst limit = 3\nvar current = limit\n",
		},
		{
			name:   "imported selector variable",
			source: "package p\nimport \"os\"\nvar current = os.ErrNotExist\n",
		},
		{
			name:   "explicit nonfunc type with func literal",
			source: "package p\nvar hook any = func() {}\n",
		},
		{
			name:   "struct field selector",
			source: "package p\ntype config struct { limit int }\nvar c = config{}\nvar limit = c.limit\n",
		},
		{
			name:   "mixed names",
			source: "package p\nvar limit, hook = 3, func() {}\n",
			want:   []string{"hook"},
		},
		{
			name:   "explicit func type",
			source: "package p\nvar hook func()\n",
			want:   []string{"hook"},
		},
		{
			name:   "named func type",
			source: "package p\ntype Hook func()\nvar hook Hook\n",
			want:   []string{"hook"},
		},
		{
			name:   "func type alias",
			source: "package p\ntype Hook = func()\nvar hook Hook\n",
			want:   []string{"hook"},
		},
		{
			name:   "func literal",
			source: "package p\nvar hook = func() {}\n",
			want:   []string{"hook"},
		},
		{
			name:   "parenthesized func literal",
			source: "package p\nvar hook = (func() {})\n",
			want:   []string{"hook"},
		},
		{
			name:   "local func identifier",
			source: "package p\nfunc launch() {}\nvar hook = launch\n",
			want:   []string{"hook"},
		},
		{
			name:   "imported func selector",
			source: "package p\nimport \"os\"\nvar hook = os.Getenv\n",
			want:   []string{"hook"},
		},
		{
			name:   "parenthesized imported func selector",
			source: "package p\nimport \"os\"\nvar hook = (os.Getenv)\n",
			want:   []string{"hook"},
		},
		{
			name:   "call returning func",
			source: "package p\nfunc makeHook() func() { return nil }\nvar hook = makeHook()\n",
			want:   []string{"hook"},
		},
		{
			name:   "func literal call returning func",
			source: "package p\nvar hook = func() func() { return nil }()\n",
			want:   []string{"hook"},
		},
		{
			name:   "type assertion to func",
			source: "package p\nvar v any = func() {}\nvar hook = v.(func())\n",
			want:   []string{"hook"},
		},
		{
			name:   "slice of funcs index",
			source: "package p\nvar hooks = []func(){}\nvar hook = hooks[0]\n",
			want:   []string{"hook"},
		},
		{
			name:   "struct field func selector",
			source: "package p\ntype config struct { hook func() }\nvar c = config{}\nvar hook = c.hook\n",
			want:   []string{"hook"},
		},
		{
			name:   "method value",
			source: "package p\ntype runner struct{}\nfunc (runner) run() {}\nvar r = runner{}\nvar hook = r.run\n",
			want:   []string{"hook"},
		},
		{
			name:   "method expression",
			source: "package p\ntype runner struct{}\nfunc (runner) run() {}\nvar hook = runner.run\n",
			want:   []string{"hook"},
		},
		{
			name:   "multivalue call",
			source: "package p\nfunc pair() (int, func()) { return 0, nil }\nvar limit, hook = pair()\n",
			want:   []string{"hook"},
		},
		{
			name:   "generic return instantiated with func",
			source: "package p\nfunc Make[T any]() T { var zero T; return zero }\nvar hook = Make[func()]()\n",
			want:   []string{"hook"},
		},
		{
			name:   "generic struct field instantiated with func",
			source: "package p\ntype Box[T any] struct { Value T }\nvar box Box[func()]\nvar hook = box.Value\n",
			want:   []string{"hook"},
		},
		{
			name:   "imported generic named func type",
			source: "package p\nimport \"iter\"\nvar seq iter.Seq[int]\n",
			want:   []string{"seq"},
		},
		{
			name:   "imported named func type",
			source: "package p\nimport \"context\"\nvar cancel context.CancelFunc\n",
			want:   []string{"cancel"},
		},
		{
			name:   "embedded method value",
			source: "package p\ntype inner struct{}\nfunc (inner) Run() {}\ntype outer struct{ inner }\nvar o outer\nvar hook = o.Run\n",
			want:   []string{"hook"},
		},
		{
			name:   "embedded pointer method expression",
			source: "package p\ntype inner struct{}\nfunc (inner) Run() {}\ntype outer struct{ *inner }\nvar hook = outer.Run\n",
			want:   []string{"hook"},
		},
		{
			name:   "embedded interface method value",
			source: "package p\ntype runner interface{ Run() }\ntype outer struct{ runner }\nvar o outer\nvar hook = o.Run\n",
			want:   []string{"hook"},
		},
		{
			name:   "embedded imported method value",
			source: "package p\nimport \"bytes\"\ntype wrapper struct{ bytes.Buffer }\nvar w wrapper\nvar hook = w.WriteString\n",
			want:   []string{"hook"},
		},
		{
			name:   "embedded generic method value",
			source: "package p\ntype inner[T any] struct{}\nfunc (inner[T]) Run() {}\ntype outer struct{ inner[int] }\nvar o outer\nvar hook = o.Run\n",
			want:   []string{"hook"},
		},
		{
			name:   "struct containing func field is not a func",
			source: "package p\ntype config struct { hook func() }\nvar c = config{}\n",
		},
		{
			name:   "slice of funcs is not a func",
			source: "package p\nvar hooks = []func(){}\n",
		},
		{
			name:   "pointer to func is not a func",
			source: "package p\nvar hook *func()\n",
		},
		{
			name:   "new pointer to func is not a func",
			source: "package p\nvar hook = new(func())\n",
		},
		{
			name:   "function returning struct with func field is not a func",
			source: "package p\ntype config struct { hook func() }\nfunc makeConfig() config { return config{} }\nvar c = makeConfig()\n",
		},
		{
			name:   "unrelated method import is not resolved",
			source: "package p\nimport \"example.invalid/missing\"\ntype unused struct{}\nfunc (unused) Run() missing.Value\nvar hook = func() {}\n",
			want:   []string{"hook"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.name+".go", tc.source, 0)
			if err != nil {
				t.Fatalf("parse source: %v", err)
			}
			if got := packageFunctionVars(fset, file); !slices.Equal(got, tc.want) {
				t.Fatalf("packageFunctionVars = %v, want %v\n%s", got, tc.want, tc.source)
			}
		})
	}
}

func TestProcHasNoPackageLevelFunctionVars(t *testing.T) {
	names, err := productionFunctionVars(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(names) > 0 {
		t.Errorf("internal/proc declares package-level function vars %v; use an explicit adapter struct", names)
	}
}

func TestPackageFunctionVarsAcrossFiles(t *testing.T) {
	fset := token.NewFileSet()
	parse := func(name, source string) *ast.File {
		t.Helper()
		file, err := parser.ParseFile(fset, name, source, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		return file
	}
	files := []*ast.File{
		parse("vars.go", "package p\nvar hook = helper\nvar typed Hook\nvar notHook = config{}\n"),
		parse("decls.go", "package p\nfunc helper() {}\ntype Hook func()\ntype config struct { hook func() }\n"),
	}
	got, err := packageFunctionVarsInFiles(fset, files...)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"hook", "typed"}
	if !slices.Equal(got, want) {
		t.Fatalf("packageFunctionVarsInFiles = %v, want %v", got, want)
	}
}

func TestPackageFunctionVarsKeepsMethodsForInterfaceSatisfaction(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "interface.go", "package p\ntype Runner interface { Run() }\ntype impl struct{}\nfunc (impl) Run() {}\ntype outer struct{ impl }\nvar _ Runner = impl{}\nvar _ Runner = outer{}\nvar hook = func() {}\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := packageFunctionVarsInFiles(fset, file)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"hook"}
	if !slices.Equal(got, want) {
		t.Fatalf("packageFunctionVarsInFiles = %v, want %v", got, want)
	}
}

func TestProductionFunctionVarsCoversPlatformsAndCrossFileDeclarations(t *testing.T) {
	dir := t.TempDir()
	write := func(name, source string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("vars.go", "package demo\nvar common = helper\nvar notHook = 3\n")
	write("helper_windows.go", "//go:build windows\n\npackage demo\nfunc helper() {}\n")
	write("helper_other.go", "//go:build !windows\n\npackage demo\nfunc helper() {}\n")
	write("windows_only.go", "//go:build windows\n\npackage demo\nvar windowsHook func()\n")
	write("darwin_cgo_only.go", "//go:build darwin && cgo\n\npackage demo\nvar darwinCgoHook func()\n")
	write("other_only.go", "//go:build !darwin && !linux && !windows\n\npackage demo\nvar otherHook func()\n")

	got, err := productionFunctionVars(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"common", "darwinCgoHook", "otherHook", "windowsHook"}
	if !slices.Equal(got, want) {
		t.Fatalf("productionFunctionVars = %v, want %v", got, want)
	}
}

func TestProductionFunctionVarsCoversNonHostArchitectures(t *testing.T) {
	dir := t.TempDir()
	write := func(name, source string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("vars.go", "package demo\nvar common = 3\n")
	write("host_windows_amd64.go", "package demo\nvar windowsAMD64Hook func()\n")
	write("host_windows_arm64.go", "package demo\nvar windowsARM64Hook func()\n")
	write("host_windows_386.go", "package demo\nvar windows386Hook func()\n")
	write("host_darwin_arm64.go", "package demo\nvar darwinARM64Hook func()\n")
	write("host_cgo_darwin_arm64.go", "//go:build darwin && arm64 && cgo\n\npackage demo\nvar darwinARM64CgoHook func()\n")
	write("host_linux_arm64.go", "package demo\nvar linuxARM64Hook func()\n")
	write("host_linux_386.go", "package demo\nvar linux386Hook func()\n")
	write("host_js_wasm.go", "package demo\nvar jsWasmHook func()\n")
	write("host_windows_amd64_cgo.go", "//go:build windows && amd64 && cgo\n\npackage demo\nvar windowsAMD64CgoHook func()\n")

	got, err := productionFunctionVars(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"darwinARM64CgoHook",
		"darwinARM64Hook",
		"jsWasmHook",
		"linux386Hook",
		"linuxARM64Hook",
		"windows386Hook",
		"windowsAMD64CgoHook",
		"windowsAMD64Hook",
		"windowsARM64Hook",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("productionFunctionVars = %v, want %v", got, want)
	}
}

func TestProductionFunctionVarsResolvesImportNamesFromDeclaredPackage(t *testing.T) {
	root := t.TempDir()
	write := func(rel, source string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/fixture\n\ngo 1.27\n")
	write("client-go/client.go", "package client\ntype Runner struct{}\nfunc (Runner) Add() {}\nfunc Make() {}\n")
	write("vars.go", "package fixture\nimport \"example.com/fixture/client-go\"\nvar makeHook = client.Make\nvar r client.Runner\nvar methodHook = r.Add\nvar notHook = 3\n")
	t.Setenv("GOMODCACHE", filepath.Join(root, "empty-modcache"))

	got, err := productionFunctionVars(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"makeHook", "methodHook"}
	if !slices.Equal(got, want) {
		t.Fatalf("productionFunctionVars = %v, want %v", got, want)
	}
}

func TestProductionFunctionVarsHonorsToolchainToolTags(t *testing.T) {
	tests := []struct {
		name   string
		env    [][2]string
		file   string
		source string
		want   []string
	}{
		{
			name:   "GOAMD64 v2",
			env:    [][2]string{{"GOAMD64", "v2"}},
			file:   "v2.go",
			source: "//go:build amd64.v2\n\npackage demo\nvar v2Hook func()\n",
			want:   []string{"v2Hook"},
		},
		{
			name:   "GOEXPERIMENT none",
			env:    [][2]string{{"GOEXPERIMENT", "none"}},
			file:   "no_json.go",
			source: "//go:build !goexperiment.jsonv2\n\npackage demo\nvar noJSONHook func()\n",
			want:   []string{"noJSONHook"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, entry := range tc.env {
				t.Setenv(entry[0], entry[1])
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.source), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := productionFunctionVars(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("productionFunctionVars = %v, want %v", got, tc.want)
			}
		})
	}
}

func writeGuardSource(t *testing.T, root, name, source string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProductionFunctionVarsIsolatesModuleRoots(t *testing.T) {
	const vars = "package fixture\nimport \"example.test/fixture/dep\"\nvar hook dep.Callback\n"
	check := func(callback string, want ...string) {
		t.Helper()
		root := t.TempDir()
		writeGuardSource(t, root, "go.mod", "module example.test/fixture\n\ngo 1.27\n")
		writeGuardSource(t, root, "vars.go", vars)
		writeGuardSource(t, root, "dep/callback.go", "package dep\ntype Callback "+callback+"\n")
		got, err := productionFunctionVars(root)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("new module with Callback %s: found %v, want %v", callback, got, want)
		}
	}
	check("int")
	check("func()", "hook")
	check("int")
}

func TestProductionFunctionVarsIsolatesModuleCaches(t *testing.T) {
	root := t.TempDir()
	writeGuardSource(t, root, "go.mod", "module example.test/root\n\ngo 1.27\n\nrequire example.test/dep v1.0.0\n")
	writeGuardSource(t, root, "vars.go", "package fixture\nimport \"example.test/dep\"\nvar hook dep.Callback\n")
	check := func(callback string, want ...string) {
		t.Helper()
		cache := t.TempDir()
		t.Setenv("GOMODCACHE", cache)
		writeGuardSource(t, cache, "example.test/dep@v1.0.0/go.mod", "module example.test/dep\n\ngo 1.27\n")
		writeGuardSource(t, cache, "example.test/dep@v1.0.0/callback.go", "package dep\ntype Callback "+callback+"\n")
		got, err := productionFunctionVars(root)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("new module cache with Callback %s: found %v, want %v", callback, got, want)
		}
	}
	check("int")
	check("func()", "hook")
	check("int")
}

func TestProductionFunctionVarsReloadsDependencyTypesWhenToolEnvChanges(t *testing.T) {
	root := t.TempDir()
	writeGuardSource(t, root, "go.mod", "module example.com/fixture\n\ngo 1.27\n")
	writeGuardSource(t, root, "dep/callback_v1.go", "//go:build !amd64.v2\n\npackage dep\ntype Callback int\nfunc Make() Callback { return 0 }\n")
	writeGuardSource(t, root, "dep/callback_v2.go", "//go:build amd64.v2\n\npackage dep\ntype Callback func()\nfunc Make() Callback { return nil }\n")
	writeGuardSource(t, root, "vars.go", "package fixture\nimport \"example.com/fixture/dep\"\nvar maker = dep.Make\nvar fromDep = dep.Make()\nvar ordinary dep.Callback\n")
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOTOOLCHAIN", "local")

	checks := []struct {
		goamd64 string
		want    []string
	}{
		{goamd64: "v1", want: []string{"maker"}},
		{goamd64: "v2", want: []string{"fromDep", "maker", "ordinary"}},
		{goamd64: "v1", want: []string{"maker"}},
	}
	for _, check := range checks {
		t.Setenv("GOAMD64", check.goamd64)
		got, err := productionFunctionVars(root)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, check.want) {
			t.Fatalf("productionFunctionVars with GOAMD64=%s = %v, want %v", check.goamd64, got, check.want)
		}
	}
}

func TestProductionFunctionVarsResolvesTransitiveExternalModuleImports(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	writeGuardSource(t, cache, "example.com/leafdep@v0.4.0/go.mod", "module example.com/leafdep\n\ngo 1.27\n")
	writeGuardSource(t, cache, "example.com/leafdep@v0.4.0/callback.go", "package leafdep\ntype Callback func()\n")
	writeGuardSource(t, cache, "example.com/middledep@v1.2.3/go.mod", "module example.com/middledep\n\ngo 1.27\n\nrequire example.com/leafdep v0.4.0\n")
	writeGuardSource(t, cache, "example.com/middledep@v1.2.3/middle.go", "package middledep\nimport \"example.com/leafdep\"\nfunc Make() leafdep.Callback { return nil }\n")
	writeGuardSource(t, root, "go.mod", "module example.com/fixture\n\ngo 1.27\n\nrequire example.com/middledep v1.2.3\n")
	writeGuardSource(t, root, "vars.go", "package fixture\nimport \"example.com/middledep\"\nvar hook = middledep.Make()\n")
	t.Setenv("GOMODCACHE", cache)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")

	got, err := productionFunctionVars(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"hook"}
	if !slices.Equal(got, want) {
		t.Fatalf("productionFunctionVars = %v, want %v", got, want)
	}
}

func TestProductionFunctionVarsDoesNotPairCgoWithUnsupportedTargets(t *testing.T) {
	dir := t.TempDir()
	source := "//go:build js && wasm && cgo\n\npackage demo\nvar jsCgoHook func()\n"
	if err := os.WriteFile(filepath.Join(dir, "js_cgo.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := productionFunctionVars(dir)
	if err == nil || !strings.Contains(err.Error(), "js_cgo.go") {
		t.Fatalf("productionFunctionVars error = %v, want uncovered js_cgo.go", err)
	}
}

func TestProductionFunctionVarsResolvesExternalModuleCacheImports(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	writeGuardSource(t, cache, "example.com/external@v1.2.3/external.go", "package external\nfunc Make() {}\ntype Runner struct{}\nfunc (Runner) Run() {}\n")
	writeGuardSource(t, root, "go.mod", "module example.com/fixture\n\ngo 1.27\n\nrequire example.com/external v1.2.3\n")
	writeGuardSource(t, root, "vars.go", "package fixture\nimport \"example.com/external\"\nvar makeHook = external.Make\nvar runner external.Runner\nvar methodHook = runner.Run\nvar notHook = 3\n")
	t.Setenv("GOMODCACHE", cache)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")

	got, err := productionFunctionVars(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"makeHook", "methodHook"}
	if !slices.Equal(got, want) {
		t.Fatalf("productionFunctionVars = %v, want %v", got, want)
	}
}

func TestGuardImporterResolvesStdlibVendoredPackageWithoutModuleCache(t *testing.T) {
	t.Setenv("GOMODCACHE", t.TempDir())
	imp, err := newGoPackageAnalyzer().importer(guardPlatform{goos: "windows", goarch: "386"})
	if err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(build.Default.GOROOT, "src", "net")
	pkg, err := imp.ImportFrom("golang.org/x/net/dns/dnsmessage", srcDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Name() != "dnsmessage" {
		t.Fatalf("imported package name = %q, want dnsmessage", pkg.Name())
	}
}

func TestProductionFunctionVarsFailsOnUnresolvedImportUsedByVar(t *testing.T) {
	dir := t.TempDir()
	source := "package demo\nimport \"example.invalid/missing\"\nvar hook = missing.Make\n"
	if err := os.WriteFile(filepath.Join(dir, "vars.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := productionFunctionVars(dir); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("productionFunctionVars error = %v, want unresolved import use to fail", err)
	}
}

func TestProductionFunctionVarsRejectsUncoveredPlatformFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vars.go"), []byte("package demo\nvar common = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "custom_build_tag.go"), []byte("//go:build custom_build_tag\n\npackage demo\nvar hook func()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := productionFunctionVars(dir); err == nil || !strings.Contains(err.Error(), "custom_build_tag.go") {
		t.Fatalf("productionFunctionVars error = %v, want uncovered custom_build_tag.go", err)
	}
}

// guardPlatform selects one production Go build variant. productionFunctionVars always checks
// the release desktop variants and adds any other Go target that covers a production file the
// core set missed.
type guardPlatform struct {
	goos   string
	goarch string
	cgo    bool
}

// guardPreferredTargets puts the platforms this app ships on before the rest of the supported
// targets reported by `go tool dist list -json`.
var guardPreferredTargets = []guardPlatform{
	{goos: "windows", goarch: "amd64"},
	{goos: "windows", goarch: "arm64"},
	{goos: "windows", goarch: "386"},
	{goos: "darwin", goarch: "arm64"},
	{goos: "darwin", goarch: "amd64"},
	{goos: "linux", goarch: "amd64"},
	{goos: "linux", goarch: "arm64"},
	{goos: "linux", goarch: "386"},
	{goos: "freebsd", goarch: "amd64"},
}

type guardToolTarget struct {
	goos         string
	goarch       string
	cgoSupported bool
}

type guardDistTarget struct {
	GOOS         string
	GOARCH       string
	CgoSupported bool
}

type guardToolTagsResult struct {
	tags []string
	err  error
}

// guardToolchain lazily asks the local Go toolchain for the supported targets and per-target
// tool tags, caching both on the instance so repeated guard runs never spawn a subprocess per
// target. Tool tags are keyed by the relevant environment as well, because tests change
// GOEXPERIMENT/GOAMD64 and the cache must not leak one configuration into another.
type guardToolchain struct {
	targetsOnce sync.Once
	targets     []guardToolTarget
	targetsErr  error

	tagsMu   sync.Mutex
	tagCache map[string]guardToolTagsResult
}

var guardToolEnvVars = []string{"GOEXPERIMENT", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM"}

var guardProcessToolEnv = guardToolEnvKey()

func newGuardToolchain() *guardToolchain {
	return &guardToolchain{tagCache: make(map[string]guardToolTagsResult)}
}

func guardToolEnvKey() string {
	var b strings.Builder
	for _, name := range guardToolEnvVars {
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(os.Getenv(name))
		b.WriteByte(0)
	}
	return b.String()
}

func guardGoCommand(args ...string) *exec.Cmd {
	goBinary := "go"
	if goroot := build.Default.GOROOT; goroot != "" {
		candidate := filepath.Join(goroot, "bin", "go")
		if runtime.GOOS == "windows" {
			candidate += ".exe"
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			goBinary = candidate
		}
	}
	return exec.Command(goBinary, args...)
}

func guardGoEnv(goos, goarch string) []string {
	out := make([]string, 0, len(os.Environ())+6)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "GOOS", "GOARCH", "GOPROXY", "GOSUMDB", "GOTOOLCHAIN", "GOWORK":
			continue
		}
		out = append(out, entry)
	}
	return append(out, "GOOS="+goos, "GOARCH="+goarch, "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOWORK=off")
}

func (tc *guardToolchain) supportedTargets() ([]guardToolTarget, error) {
	tc.targetsOnce.Do(func() {
		tc.targets, tc.targetsErr = loadGuardTargets()
	})
	return tc.targets, tc.targetsErr
}

func loadGuardTargets() ([]guardToolTarget, error) {
	cmd := guardGoCommand("tool", "dist", "list", "-json")
	if goroot := build.Default.GOROOT; goroot != "" {
		cmd.Dir = filepath.Join(goroot, "src")
	}
	cmd.Env = guardGoEnv(runtime.GOOS, runtime.GOARCH)
	raw, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("go tool dist list -json: %s: %w", strings.TrimSpace(string(exitErr.Stderr)), err)
		}
		return nil, fmt.Errorf("go tool dist list -json: %w", err)
	}
	var listed []guardDistTarget
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, fmt.Errorf("go tool dist list -json: %w", err)
	}
	if len(listed) == 0 {
		return nil, fmt.Errorf("go tool dist list -json returned no targets")
	}
	targets := make([]guardToolTarget, 0, len(listed))
	seen := make(map[string]bool, len(listed))
	for _, preferred := range guardPreferredTargets {
		for _, target := range listed {
			if target.GOOS == preferred.goos && target.GOARCH == preferred.goarch {
				key := target.GOOS + "/" + target.GOARCH
				if !seen[key] {
					targets = append(targets, guardToolTarget{goos: target.GOOS, goarch: target.GOARCH, cgoSupported: target.CgoSupported})
					seen[key] = true
				}
				break
			}
		}
	}
	for _, target := range listed {
		key := target.GOOS + "/" + target.GOARCH
		if seen[key] {
			continue
		}
		targets = append(targets, guardToolTarget{goos: target.GOOS, goarch: target.GOARCH, cgoSupported: target.CgoSupported})
		seen[key] = true
	}
	return targets, nil
}

func (tc *guardToolchain) toolTags(platform guardPlatform) ([]string, error) {
	envKey := guardToolEnvKey()
	if envKey == guardProcessToolEnv && platform.goos == build.Default.GOOS && platform.goarch == build.Default.GOARCH {
		return slices.Clone(build.Default.ToolTags), nil
	}
	key := platform.goos + "/" + platform.goarch + "\x00" + envKey
	tc.tagsMu.Lock()
	if cached, ok := tc.tagCache[key]; ok {
		tc.tagsMu.Unlock()
		return slices.Clone(cached.tags), cached.err
	}
	tc.tagsMu.Unlock()
	tags, err := loadGuardToolTags(platform)
	tc.tagsMu.Lock()
	tc.tagCache[key] = guardToolTagsResult{tags: slices.Clone(tags), err: err}
	tc.tagsMu.Unlock()
	return tags, err
}

func loadGuardToolTags(platform guardPlatform) ([]string, error) {
	cmd := guardGoCommand("list", "-f", "{{context.ToolTags}}", "unsafe")
	if goroot := build.Default.GOROOT; goroot != "" {
		cmd.Dir = filepath.Join(goroot, "src")
	}
	cmd.Env = guardGoEnv(platform.goos, platform.goarch)
	raw, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("go list tool tags for %s/%s: %s: %w", platform.goos, platform.goarch, strings.TrimSpace(string(exitErr.Stderr)), err)
		}
		return nil, fmt.Errorf("go list tool tags for %s/%s: %w", platform.goos, platform.goarch, err)
	}
	text := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(text, "[") || !strings.HasSuffix(text, "]") {
		return nil, fmt.Errorf("go list tool tags for %s/%s: unexpected output %q", platform.goos, platform.goarch, text)
	}
	return strings.Fields(strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(text, "["), "]"))), nil
}

func (tc *guardToolchain) newBuildContext(platform guardPlatform, withToolTags bool) (build.Context, error) {
	ctx := build.Default
	ctx.GOOS = platform.goos
	ctx.GOARCH = platform.goarch
	ctx.CgoEnabled = platform.cgo
	ctx.ToolTags = nil
	if withToolTags {
		tags, err := tc.toolTags(platform)
		if err != nil {
			return build.Context{}, err
		}
		ctx.ToolTags = tags
	}
	return ctx, nil
}

func isGuardCorePlatform(platform guardPlatform) bool {
	switch platform {
	case guardPlatform{goos: "windows", goarch: "amd64"},
		guardPlatform{goos: "windows", goarch: "arm64"},
		guardPlatform{goos: "darwin", goarch: "amd64"},
		guardPlatform{goos: "darwin", goarch: "arm64"},
		guardPlatform{goos: "darwin", goarch: "arm64", cgo: true},
		guardPlatform{goos: "linux", goarch: "amd64"},
		guardPlatform{goos: "freebsd", goarch: "amd64"}:
		return true
	}
	return false
}

func guardPlatformCandidatesFor(targets []guardToolTarget) []guardPlatform {
	candidates := make([]guardPlatform, 0, 2*len(targets))
	for _, target := range targets {
		candidates = append(candidates, guardPlatform{goos: target.goos, goarch: target.goarch})
	}
	for _, target := range targets {
		if target.cgoSupported {
			candidates = append(candidates, guardPlatform{goos: target.goos, goarch: target.goarch, cgo: true})
		}
	}
	return candidates
}

func matchGuardFiles(ctx build.Context, dir string, files []string) ([]string, error) {
	selected := make([]string, 0, len(files))
	for _, base := range files {
		match, err := ctx.MatchFile(dir, base)
		if err != nil {
			return nil, fmt.Errorf("%s/%s: %w", dir, base, err)
		}
		if match {
			selected = append(selected, base)
		}
	}
	return selected, nil
}

// fileMentionsToolTag reports whether a file has a build constraint line that could depend on
// toolchain tool tags. Tool tags (goexperiment.* and arch feature tags such as amd64.v2) contain
// a dot; plain custom tags cannot be satisfied by loading tool tags.
func fileMentionsToolTag(path string) (bool, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "package ") {
			break
		}
		if !constraint.IsGoBuild(trimmed) && !constraint.IsPlusBuild(trimmed) {
			continue
		}
		if strings.Contains(trimmed, ".") {
			return true, nil
		}
	}
	return false, nil
}

// productionFunctionVars returns every package-level function-typed var name declared by the
// production Go files in dir, unioned over all guarded build variants. Every production file must
// belong to at least one variant; otherwise the guard fails instead of silently skipping it.
func productionFunctionVars(dir string) ([]string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil, err
	}
	var productionFiles []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		productionFiles = append(productionFiles, entry.Name())
	}
	sort.Strings(productionFiles)
	if len(productionFiles) == 0 {
		return nil, nil
	}

	analyzer := hygieneGoAnalyzer
	analyzer.mu.Lock()
	defer analyzer.mu.Unlock()

	targets, err := analyzer.toolchain.supportedTargets()
	if err != nil {
		return nil, err
	}
	candidates := guardPlatformCandidatesFor(targets)
	needed := make(map[guardPlatform]bool)
	prelimCovered := make(map[string]bool)
	for _, platform := range candidates {
		ctx, err := analyzer.toolchain.newBuildContext(platform, false)
		if err != nil {
			return nil, err
		}
		selected, err := matchGuardFiles(ctx, absDir, productionFiles)
		if err != nil {
			return nil, err
		}
		if len(selected) == 0 {
			continue
		}
		addsCoverage := false
		for _, base := range selected {
			if !prelimCovered[base] {
				addsCoverage = true
				break
			}
		}
		if !addsCoverage && !isGuardCorePlatform(platform) {
			continue
		}
		needed[platform] = true
		for _, base := range selected {
			prelimCovered[base] = true
		}
	}

	selectedByPlatform := make(map[guardPlatform][]string)
	covered := make(map[string]bool, len(productionFiles))
	for _, platform := range candidates {
		if !needed[platform] {
			continue
		}
		ctx, err := analyzer.toolchain.newBuildContext(platform, true)
		if err != nil {
			return nil, err
		}
		selected, err := matchGuardFiles(ctx, absDir, productionFiles)
		if err != nil {
			return nil, err
		}
		selectedByPlatform[platform] = selected
		for _, base := range selected {
			covered[base] = true
		}
	}

	// Files gated on tool tags (for example amd64.v2 or goexperiment.jsonv2) do not match the
	// tooltag-free preliminary pass. Load exact tool tags lazily only for the remaining targets
	// when such a file is still uncovered.
	for {
		uncovered := make([]string, 0)
		for _, base := range productionFiles {
			if !covered[base] {
				uncovered = append(uncovered, base)
			}
		}
		if len(uncovered) == 0 {
			break
		}
		progress := false
		for _, base := range uncovered {
			toolDependent, readErr := fileMentionsToolTag(filepath.Join(absDir, base))
			if readErr != nil {
				return nil, readErr
			}
			if !toolDependent {
				continue
			}
			for _, platform := range candidates {
				if needed[platform] {
					continue
				}
				ctx, err := analyzer.toolchain.newBuildContext(platform, true)
				if err != nil {
					return nil, err
				}
				match, matchErr := ctx.MatchFile(absDir, base)
				if matchErr != nil {
					return nil, fmt.Errorf("%s/%s: %w", dir, base, matchErr)
				}
				if !match {
					continue
				}
				selected, selectErr := matchGuardFiles(ctx, absDir, productionFiles)
				if selectErr != nil {
					return nil, selectErr
				}
				needed[platform] = true
				selectedByPlatform[platform] = selected
				for _, sel := range selected {
					covered[sel] = true
				}
				progress = true
				break
			}
			if progress {
				break
			}
		}
		if !progress {
			break
		}
	}

	var uncovered []string
	for _, base := range productionFiles {
		if !covered[base] {
			uncovered = append(uncovered, base)
		}
	}
	if len(uncovered) > 0 {
		return nil, fmt.Errorf("%s has production Go files not covered by guard platforms: %s", dir, strings.Join(uncovered, ", "))
	}

	names := make(map[string]bool)
	for _, platform := range candidates {
		if !needed[platform] {
			continue
		}
		selected := selectedByPlatform[platform]
		if len(selected) == 0 {
			continue
		}
		files := make([]*ast.File, 0, len(selected))
		for _, base := range selected {
			file, parseErr := parser.ParseFile(analyzer.fset, filepath.Join(absDir, base), nil, 0)
			if parseErr != nil {
				return nil, parseErr
			}
			files = append(files, file)
		}
		vars, checkErr := analyzer.functionVarsLocked(analyzer.fset, files, platform, "example/"+filepath.Base(absDir))
		if checkErr != nil {
			return nil, fmt.Errorf("%s [%s/%s cgo=%v]: %w", dir, platform.goos, platform.goarch, platform.cgo, checkErr)
		}
		for _, name := range vars {
			names[name] = true
		}
	}
	result := make([]string, 0, len(names))
	for name := range names {
		result = append(result, name)
	}
	sort.Strings(result)
	return result, nil
}

// packageFunctionVars is the single-file test entrypoint used by the Go-semantics
// counterexamples. Production guards call productionFunctionVars so files are type-checked as a
// package across declarations and build variants.
func packageFunctionVars(fset *token.FileSet, file *ast.File) []string {
	names, err := packageFunctionVarsInFiles(fset, file)
	if err != nil {
		panic(err)
	}
	return names
}

func packageFunctionVarsInFiles(fset *token.FileSet, files ...*ast.File) ([]string, error) {
	analyzer := hygieneGoAnalyzer
	analyzer.mu.Lock()
	defer analyzer.mu.Unlock()
	host := guardPlatform{goos: runtime.GOOS, goarch: runtime.GOARCH}
	names, firstErr := analyzer.functionVarsLocked(fset, files, host, "example/source")
	if firstErr == nil {
		return names, nil
	}
	targets, err := analyzer.toolchain.supportedTargets()
	if err != nil {
		return nil, err
	}
	// A source snippet can import a platform-specific package while still being valid Go for
	// that target; try the other guarded build variants before reporting the type-check error.
	for _, platform := range guardPlatformCandidatesFor(targets) {
		if platform == host {
			continue
		}
		names, err := analyzer.functionVarsLocked(fset, files, platform, "example/source")
		if err == nil {
			return names, nil
		}
	}
	return nil, firstErr
}

type guardImporterKey struct {
	platform guardPlatform
	envKey   string
}

type goPackageAnalyzer struct {
	mu        sync.Mutex
	fset      *token.FileSet
	toolchain *guardToolchain
	importers map[guardImporterKey]*guardImporter
}

var hygieneGoAnalyzer = newGoPackageAnalyzer()

func newGoPackageAnalyzer() *goPackageAnalyzer {
	return &goPackageAnalyzer{
		fset:      token.NewFileSet(),
		toolchain: newGuardToolchain(),
		importers: make(map[guardImporterKey]*guardImporter),
	}
}

func (a *goPackageAnalyzer) importer(platform guardPlatform) (*guardImporter, error) {
	key := guardImporterKey{platform: platform, envKey: guardToolEnvKey()}
	if imp := a.importers[key]; imp != nil {
		return imp, nil
	}
	ctx, err := a.toolchain.newBuildContext(platform, true)
	if err != nil {
		return nil, err
	}
	imp := &guardImporter{
		fset:         a.fset,
		ctx:          ctx,
		pkgs:         make(map[string]*types.Package),
		loading:      make(map[string]bool),
		modules:      make(map[string]*goModule),
		packageInfos: make(map[string]*build.Package),
		packageNames: make(map[string]string),
	}
	a.importers[key] = imp
	return imp, nil
}

// guardImporter resolves and type-checks the exact target-platform package source with
// go/types. Import resolution only uses local sources; querying the Go toolchain for
// supported targets and build tags is separate and cannot fetch dependencies.
type guardImporter struct {
	fset         *token.FileSet
	ctx          build.Context
	pkgs         map[string]*types.Package
	loading      map[string]bool
	modules      map[string]*goModule
	packageInfos map[string]*build.Package
	packageNames map[string]string
	rootModule   *goModule
}

func (imp *guardImporter) Import(importPath string) (*types.Package, error) {
	return imp.ImportFrom(importPath, "", 0)
}

func (imp *guardImporter) ImportFrom(importPath, srcDir string, mode types.ImportMode) (*types.Package, error) {
	if importPath == "unsafe" {
		return types.Unsafe, nil
	}
	// The same import path can refer to another checkout, module cache or
	// GOROOT vendor directory. Resolve it before reusing a package identity.
	dir, pkgInfo, err := imp.packageInfo(importPath, srcDir)
	if err != nil {
		return nil, err
	}
	if pkg := imp.pkgs[dir]; pkg != nil {
		return pkg, nil
	}
	if imp.loading[dir] {
		return nil, fmt.Errorf("import cycle through %q", importPath)
	}
	imp.loading[dir] = true
	defer delete(imp.loading, dir)
	var files []*ast.File
	for _, base := range append(append([]string(nil), pkgInfo.GoFiles...), pkgInfo.CgoFiles...) {
		file, parseErr := parser.ParseFile(imp.fset, filepath.Join(dir, base), nil, 0)
		if parseErr != nil {
			return nil, parseErr
		}
		files = append(files, file)
	}
	pkg := types.NewPackage(importPath, pkgInfo.Name)
	var typeErrs []string
	conf := types.Config{
		Importer:                 imp,
		IgnoreFuncBodies:         true,
		FakeImportC:              true,
		DisableUnusedImportCheck: true,
		Sizes:                    types.SizesFor("gc", imp.ctx.GOARCH),
		Error: func(err error) {
			if te, ok := err.(types.Error); ok && te.Soft {
				return
			}
			typeErrs = append(typeErrs, err.Error())
		},
	}
	if err := types.NewChecker(&conf, imp.fset, pkg, nil).Files(files); err != nil && len(typeErrs) == 0 {
		typeErrs = append(typeErrs, err.Error())
	}
	if len(typeErrs) > 0 {
		return nil, fmt.Errorf("type-check imported package %s: %s", importPath, strings.Join(typeErrs, "; "))
	}
	imp.pkgs[dir] = pkg
	return pkg, nil
}

func (imp *guardImporter) setRootModule(fset *token.FileSet, files []*ast.File) {
	if len(files) == 0 {
		return
	}
	filename := fset.Position(files[0].Pos()).Filename
	if filename == "" {
		return
	}
	dir := filepath.Dir(filename)
	if !filepath.IsAbs(dir) {
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
	}
	imp.rootModule = imp.moduleFor(dir)
}

func (imp *guardImporter) moduleFor(dir string) *goModule {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	if mod, ok := imp.modules[abs]; ok {
		return mod
	}
	mod, _ := findGoModule(abs)
	imp.modules[abs] = mod
	return mod
}

func (imp *guardImporter) packageInfoAt(dir, importPath string) (*build.Package, error) {
	if info := imp.packageInfos[dir]; info != nil {
		return info, nil
	}
	info, err := imp.ctx.ImportDir(dir, 0)
	if err != nil {
		return nil, fmt.Errorf("import %q: %w", importPath, err)
	}
	imp.packageInfos[dir] = info
	return info, nil
}

func (imp *guardImporter) packageInfo(importPath, srcDir string) (string, *build.Package, error) {
	dir, err := imp.resolveImportDir(importPath, srcDir)
	if err != nil {
		return "", nil, err
	}
	info, err := imp.packageInfoAt(dir, importPath)
	if err != nil {
		return "", nil, err
	}
	return dir, info, nil
}

func (imp *guardImporter) packageName(importPath, srcDir string) (string, error) {
	dir, err := imp.resolveImportDir(importPath, srcDir)
	if err != nil {
		return "", err
	}
	if name, ok := imp.packageNames[dir]; ok {
		return name, nil
	}
	info, err := imp.packageInfoAt(dir, importPath)
	if err != nil {
		return "", err
	}
	imp.packageNames[dir] = info.Name
	return info.Name, nil
}

func (imp *guardImporter) resolveImportDir(importPath, srcDir string) (string, error) {
	goroot := imp.ctx.GOROOT
	if goroot == "" {
		goroot = build.Default.GOROOT
	}
	stdDir := filepath.Join(goroot, "src", filepath.FromSlash(importPath))
	if isDir(stdDir) {
		return stdDir, nil
	}
	if vendor := gorootVendorDir(goroot, srcDir, importPath); vendor != "" {
		return vendor, nil
	}
	if srcDir == "" {
		srcDir = "."
	}
	var modules []*goModule
	if mod := imp.moduleFor(srcDir); mod != nil {
		modules = append(modules, mod)
	}
	if imp.rootModule != nil && (len(modules) == 0 || modules[0] != imp.rootModule) {
		modules = append(modules, imp.rootModule)
	}
	for _, mod := range modules {
		if dir := mod.resolve(importPath); dir != "" {
			return dir, nil
		}
	}
	return "", fmt.Errorf("cannot resolve import %q from %q without the go command", importPath, srcDir)
}

// gorootVendorDir applies Go's vendor search for packages imported by the standard library.
func gorootVendorDir(goroot, srcDir, importPath string) string {
	if srcDir == "" {
		return ""
	}
	gorootSrc, err := filepath.Abs(filepath.Join(goroot, "src"))
	if err != nil {
		return ""
	}
	dir, err := filepath.Abs(srcDir)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(gorootSrc, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	for {
		vendor := filepath.Join(dir, "vendor", filepath.FromSlash(importPath))
		if isDir(vendor) {
			return vendor
		}
		if dir == gorootSrc {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

type replaceRule struct {
	localDir string
	path     string
	version  string
}

type goModule struct {
	root     string
	path     string
	requires map[string]string
	replaces map[string]replaceRule
}

func (mod *goModule) resolve(importPath string) string {
	if mod.path != "" && (importPath == mod.path || strings.HasPrefix(importPath, mod.path+"/")) {
		rel := strings.TrimPrefix(strings.TrimPrefix(importPath, mod.path), "/")
		dir := filepath.Join(mod.root, filepath.FromSlash(rel))
		if isDir(dir) {
			return dir
		}
	}
	best := ""
	for required := range mod.requires {
		if importPath == required || strings.HasPrefix(importPath, required+"/") {
			if len(required) > len(best) {
				best = required
			}
		}
	}
	for replaced := range mod.replaces {
		if importPath == replaced || strings.HasPrefix(importPath, replaced+"/") {
			if len(replaced) > len(best) {
				best = replaced
			}
		}
	}
	if best == "" {
		return ""
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(importPath, best), "/")
	if rule, ok := mod.replaces[best]; ok {
		if rule.localDir != "" {
			dir := filepath.Join(rule.localDir, filepath.FromSlash(rel))
			if isDir(dir) {
				return dir
			}
			return ""
		}
		version := rule.version
		if version == "" {
			version = mod.requires[best]
		}
		return moduleCachePackageDir(rule.path, version, rel)
	}
	return moduleCachePackageDir(best, mod.requires[best], rel)
}

func findGoModule(start string) (*goModule, error) {
	dir := start
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		gomod := filepath.Join(dir, "go.mod")
		if info, err := os.Stat(gomod); err == nil && !info.IsDir() {
			return loadGoModule(gomod)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil, nil
		}
		dir = parent
	}
}

func loadGoModule(gomod string) (*goModule, error) {
	raw, err := os.ReadFile(gomod)
	if err != nil {
		return nil, err
	}
	mod := &goModule{
		root:     filepath.Dir(gomod),
		requires: make(map[string]string),
		replaces: make(map[string]replaceRule),
	}
	handle := func(keyword string, fields []string) {
		switch keyword {
		case "module":
			if len(fields) >= 1 {
				mod.path = fields[0]
			}
		case "require":
			if len(fields) >= 2 {
				mod.requires[fields[0]] = fields[1]
			}
		case "replace":
			arrow := -1
			for i, field := range fields {
				if field == "=>" {
					arrow = i
					break
				}
			}
			if arrow <= 0 || arrow+1 >= len(fields) {
				return
			}
			oldPath := fields[0]
			right := fields[arrow+1:]
			if strings.HasPrefix(right[0], ".") || filepath.IsAbs(right[0]) {
				local := right[0]
				if !filepath.IsAbs(local) {
					local = filepath.Join(mod.root, local)
				}
				mod.replaces[oldPath] = replaceRule{localDir: filepath.Clean(local)}
				return
			}
			version := ""
			if len(right) >= 2 {
				version = right[1]
			}
			mod.replaces[oldPath] = replaceRule{path: right[0], version: version}
		}
	}
	block := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "module":
			handle("module", fields[1:])
		case "require", "replace", "exclude", "retract":
			if len(fields) == 2 && fields[1] == "(" {
				block = fields[0]
				continue
			}
			if block == "" {
				handle(fields[0], fields[1:])
			}
		case ")":
			block = ""
		default:
			if block != "" {
				handle(block, fields)
			}
		}
	}
	return mod, nil
}

func moduleCachePackageDir(modulePath, version, rel string) string {
	if modulePath == "" || version == "" {
		return ""
	}
	cache := os.Getenv("GOMODCACHE")
	if cache == "" {
		gopath := os.Getenv("GOPATH")
		if gopath == "" {
			gopath = build.Default.GOPATH
		}
		for _, entry := range filepath.SplitList(gopath) {
			if entry != "" {
				cache = filepath.Join(entry, "pkg", "mod")
				break
			}
		}
	}
	if cache == "" {
		return ""
	}
	base := filepath.Join(cache, filepath.FromSlash(escapeModulePath(modulePath+"@"+version)))
	dir := filepath.Join(base, filepath.FromSlash(rel))
	if isDir(dir) {
		return dir
	}
	return ""
}

func escapeModulePath(modulePath string) string {
	var b strings.Builder
	for _, r := range modulePath {
		if 'A' <= r && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func importLocalName(imp *guardImporter, spec *ast.ImportSpec, srcDir string) (string, error) {
	if spec.Name != nil {
		return spec.Name.Name, nil
	}
	if spec.Path == nil {
		return "", fmt.Errorf("import spec without path")
	}
	importPath, err := strconv.Unquote(spec.Path.Value)
	if err != nil {
		return "", err
	}
	return imp.packageName(importPath, srcDir)
}

// prunePackageFiles keeps every var, const and type declaration, plus only the funcs and (unless
// keepAllMethods is set) methods named by a package-level var, and drops imports those
// declarations do not reference. go/types then resolves the real function types (including
// cross-file declarations, generics, imported types, method values/expressions and promoted
// methods) without compiling unrelated functions' dependencies such as the desktop server graph.
// When a declaration needs the complete method set for interface satisfaction, the caller retries
// with keepAllMethods set.
func prunePackageFiles(imp *guardImporter, fset *token.FileSet, files []*ast.File, keepAllMethods bool) ([]*ast.File, error) {
	neededFuncs := make(map[string]bool)
	for _, file := range files {
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				ast.Inspect(vs, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok {
						neededFuncs[id.Name] = true
					}
					return true
				})
			}
		}
	}
	pruned := make([]*ast.File, 0, len(files))
	for _, file := range files {
		srcDir := filepath.Dir(fset.PositionFor(file.Package, false).Filename)
		var kept []ast.Decl
		usedSelectors := make(map[string]bool)
		scanSelectors := func(node ast.Node) {
			if node == nil {
				return
			}
			ast.Inspect(node, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok {
						usedSelectors[id.Name] = true
					}
				}
				return true
			})
		}
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				if d.Tok == token.IMPORT {
					continue
				}
				kept = append(kept, decl)
				scanSelectors(decl)
			case *ast.FuncDecl:
				if !neededFuncs[d.Name.Name] && !(keepAllMethods && d.Recv != nil) {
					continue
				}
				kept = append(kept, d)
				if d.Recv != nil {
					scanSelectors(d.Recv)
				}
				if d.Type != nil {
					scanSelectors(d.Type)
				}
			default:
				continue
			}
		}
		var importDecls []ast.Decl
		var keptImports []*ast.ImportSpec
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.IMPORT {
				continue
			}
			var specs []ast.Spec
			for _, spec := range gd.Specs {
				importSpec, ok := spec.(*ast.ImportSpec)
				if !ok {
					continue
				}
				name, resolveErr := importLocalName(imp, importSpec, srcDir)
				if resolveErr != nil {
					// An unused import may come from a module whose source is not in the
					// local cache. Dropping it is fail-closed: if a kept declaration still
					// references the package, go/types reports the undefined identifier.
					continue
				}
				if name == "_" {
					continue
				}
				if name != "." && !usedSelectors[name] {
					continue
				}
				specs = append(specs, importSpec)
				keptImports = append(keptImports, importSpec)
			}
			if len(specs) > 0 {
				copied := *gd
				copied.Specs = specs
				importDecls = append(importDecls, &copied)
			}
		}
		filtered := *file
		filtered.Decls = append(importDecls, kept...)
		filtered.Imports = keptImports
		pruned = append(pruned, &filtered)
	}
	return pruned, nil
}

func (a *goPackageAnalyzer) functionVarsLocked(checkFset *token.FileSet, files []*ast.File, platform guardPlatform, pkgPath string) ([]string, error) {
	imp, err := a.importer(platform)
	if err != nil {
		return nil, err
	}
	imp.setRootModule(checkFset, files)
	pruned, err := prunePackageFiles(imp, checkFset, files, false)
	if err != nil {
		return nil, err
	}
	names, checkErr := a.checkFilesLocked(checkFset, files, pruned, platform, pkgPath)
	if checkErr == nil {
		return names, nil
	}
	allMethods, pruneErr := prunePackageFiles(imp, checkFset, files, true)
	if pruneErr != nil {
		return nil, checkErr
	}
	retryNames, retryErr := a.checkFilesLocked(checkFset, files, allMethods, platform, pkgPath)
	if retryErr == nil {
		return retryNames, nil
	}
	return nil, checkErr
}

func (a *goPackageAnalyzer) checkFilesLocked(checkFset *token.FileSet, original, pruned []*ast.File, platform guardPlatform, pkgPath string) ([]string, error) {
	imp, err := a.importer(platform)
	if err != nil {
		return nil, err
	}
	imp.setRootModule(checkFset, original)
	var typeErrs []string
	info := &types.Info{Defs: make(map[*ast.Ident]types.Object)}
	conf := types.Config{
		Importer:                 imp,
		IgnoreFuncBodies:         true,
		FakeImportC:              true,
		DisableUnusedImportCheck: true,
		Sizes:                    types.SizesFor("gc", platform.goarch),
		Error: func(err error) {
			if te, ok := err.(types.Error); ok && te.Soft {
				return
			}
			typeErrs = append(typeErrs, err.Error())
		},
	}
	if _, err := conf.Check(pkgPath, checkFset, pruned, info); err != nil && len(typeErrs) == 0 {
		typeErrs = append(typeErrs, err.Error())
	}
	if len(typeErrs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(typeErrs, "; "))
	}
	var names []string
	for _, file := range original {
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, id := range vs.Names {
					if id.Name == "_" {
						continue
					}
					obj := info.Defs[id]
					if obj == nil {
						return nil, fmt.Errorf("missing type info for package var %s", id.Name)
					}
					if _, ok := obj.Type().Underlying().(*types.Signature); ok {
						names = append(names, id.Name)
					}
				}
			}
		}
	}
	return names, nil
}

func mentionsRuntimeGOOS(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if ok && id.Name == "runtime" && sel.Sel.Name == "GOOS" {
			found = true
			return false
		}
		return true
	})
	return found
}

func startsWithReturnOrSkip(block *ast.BlockStmt) bool {
	if block == nil || len(block.List) == 0 {
		return false
	}
	switch stmt := block.List[0].(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.ExprStmt:
		call, ok := stmt.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return ok && (sel.Sel.Name == "Skip" || sel.Sel.Name == "Skipf" || sel.Sel.Name == "SkipNow")
	default:
		return false
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
