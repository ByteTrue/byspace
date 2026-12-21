package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoNestedDaemonLookupOnLoadDaemonConfig guards against reading cfg["daemon"] from the map
// returned by LoadDaemonConfig: LoadDaemonConfig already unwraps the persisted `daemon` object,
// so indexing "daemon" silently returns nil.
func TestNoNestedDaemonLookupOnLoadDaemonConfig(t *testing.T) {
	root := filepath.Clean("..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}
		cfgVars := collectLoadDaemonConfigVars(file)
		ast.Inspect(file, func(n ast.Node) bool {
			idx, ok := n.(*ast.IndexExpr)
			if !ok || !isStringLiteral(idx.Index, "daemon") {
				return true
			}
			if isLoadDaemonConfigCall(idx.X) {
				pos := fset.Position(idx.Pos())
				t.Errorf("%s:%d indexes LoadDaemonConfig()[\"daemon\"]; LoadDaemonConfig already unwraps the daemon section", pos.Filename, pos.Line)
				return true
			}
			if ident, ok := idx.X.(*ast.Ident); ok && cfgVars[ident.Obj] {
				pos := fset.Position(idx.Pos())
				t.Errorf("%s:%d indexes %s[\"daemon\"]; LoadDaemonConfig already unwraps the daemon section", pos.Filename, pos.Line, ident.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func collectLoadDaemonConfigVars(file *ast.File) map[*ast.Object]bool {
	vars := make(map[*ast.Object]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, rhs := range assign.Rhs {
			if i >= len(assign.Lhs) || !isLoadDaemonConfigCall(rhs) {
				continue
			}
			if ident, ok := assign.Lhs[i].(*ast.Ident); ok && ident.Obj != nil {
				vars[ident.Obj] = true
			}
		}
		return true
	})
	return vars
}

func isLoadDaemonConfigCall(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "LoadDaemonConfig"
}

func isStringLiteral(expr ast.Expr, want string) bool {
	lit, ok := expr.(*ast.BasicLit)
	return ok && lit.Kind == token.STRING && lit.Value == `"`+want+`"`
}
