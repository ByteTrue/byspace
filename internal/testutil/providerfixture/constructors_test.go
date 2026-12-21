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
						isolated = isolated || fn.Name == "isolatedServerOptions" || fn.Name == "isolatedCLIServerOptions"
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
