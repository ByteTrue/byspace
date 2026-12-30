package providerfixture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"testing"
)

// The sentinel tests prove the adapters' behavior; this inventory prevents a new
// ordinary constructor from silently bypassing those tested adapters.
func TestServerConstructorsUseProviderIsolation(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	internal := filepath.Join(filepath.Dir(source), "..", "..")
	for _, pkg := range []string{"server", "cli", "tray"} {
		files, err := filepath.Glob(filepath.Join(internal, pkg, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, path := range files {
			positions := token.NewFileSet()
			file, err := parser.ParseFile(positions, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || !isServerConstructor(call, pkg) {
					return true
				}
				count++
				isolated := false
				ast.Inspect(call, func(node ast.Node) bool {
					adapter, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					switch fn := adapter.Fun.(type) {
					case *ast.Ident:
						isolated = isolated || fn.Name == "isolatedServerOptions" || fn.Name == "isolatedCLIServerOptions" || fn.Name == "isolatedStartupOptions"
					case *ast.SelectorExpr:
						owner, ok := fn.X.(*ast.Ident)
						isolated = isolated || ok && owner.Name == "providerfixture" && fn.Sel.Name == "Configure"
					}
					return true
				})
				if !isolated {
					t.Errorf("%s bypasses provider fixture isolation", positions.Position(call.Pos()))
				}
				return true
			})
		}
		t.Logf("internal/%s: %d server constructors checked", pkg, count)
		if count == 0 {
			t.Fatalf("inventory found no server constructors in internal/%s", pkg)
		}
	}
}

// Ordinary suites must isolate ambient variable families before
// any test or fixture runs, including when a developer shell injects them.
func TestServerAndCLIProveEnvironmentIsolationInTestMain(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	internal := filepath.Join(filepath.Dir(source), "..", "..")
	for _, pkg := range []string{"server", "cli", "tray", "daemon", "agent/providers"} {
		files, err := filepath.Glob(filepath.Join(internal, pkg, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, path := range files {
			positions := token.NewFileSet()
			file, err := parser.ParseFile(positions, path, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, declaration := range file.Decls {
				fn, ok := declaration.(*ast.FuncDecl)
				if !ok || fn.Name.Name != "TestMain" || fn.Body == nil {
					continue
				}
				found++
				isolated := false
				ast.Inspect(fn.Body, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					switch callee := call.Fun.(type) {
					case *ast.SelectorExpr:
						owner, ok := callee.X.(*ast.Ident)
						isolated = isolated || ok && owner.Name == "testutil" && callee.Sel.Name == "IsolateProcessEnv"
					case *ast.Ident:
						isolated = isolated || callee.Name == "IsolateProcessEnv"
					}
					return true
				})
				if !isolated {
					t.Errorf("%s: TestMain does not call testutil.IsolateProcessEnv", positions.Position(fn.Pos()))
				}
			}
		}
		if found != 1 {
			t.Fatalf("internal/%s: found %d TestMain declarations, want 1", pkg, found)
		}
	}
}

// Status deliberately probes the CLI host, outside daemon provider config.
// Every test that invokes it must own those executables as well as its server.
func TestDaemonStatusTestsUseControlledHealthExecutables(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	files, err := filepath.Glob(filepath.Join(filepath.Dir(source), "..", "..", "cli", "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, path := range files {
		positions := token.NewFileSet()
		file, err := parser.ParseFile(positions, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			fn, ok := declaration.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			status, controlled := false, false
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				name, ok := call.Fun.(*ast.Ident)
				if !ok {
					return true
				}
				controlled = controlled || name.Name == "installCLIHealthExecutables"
				if name.Name == "Main" {
					ast.Inspect(call, func(node ast.Node) bool {
						literal, ok := node.(*ast.BasicLit)
						status = status || ok && literal.Value == `"status"`
						return true
					})
				}
				return true
			})
			if status {
				count++
				if !controlled {
					t.Errorf("%s: %s invokes status without controlled health executables", positions.Position(fn.Pos()), fn.Name.Name)
				}
			}
		}
	}
	if count == 0 {
		t.Fatal("inventory found no daemon status tests")
	}
	t.Logf("checked %d explicit status callers", count)
}

func isServerConstructor(call *ast.CallExpr, pkg string) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return pkg == "server" && fn.Name == "New"
	case *ast.SelectorExpr:
		owner, ok := fn.X.(*ast.Ident)
		return ok && owner.Name == "server" && fn.Sel.Name == "New"
	}
	return false
}
