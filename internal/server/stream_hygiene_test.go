package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestStreamTimelineDoesNotPollListSubagents guards against reintroducing per-token ListSubagents
// calls inside `case "byspace_stream_timeline"`, which previously amplified broadcasts by >100x on
// Pi and triggered disk/HTTP scans on every streaming delta for Claude and OpenCode.
func TestStreamTimelineDoesNotPollListSubagents(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	foundCase := false
	ast.Inspect(file, func(n ast.Node) bool {
		cc, ok := n.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, expr := range cc.List {
			lit, ok := expr.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || lit.Value != `"byspace_stream_timeline"` {
				continue
			}
			foundCase = true
			for _, stmt := range cc.Body {
				ast.Inspect(stmt, func(inner ast.Node) bool {
					call, ok := inner.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if ok && sel.Sel.Name == "ListSubagents" {
						pos := fset.Position(call.Pos())
						t.Errorf("server.go:%d calls ListSubagents inside case \"byspace_stream_timeline\"", pos.Line)
					}
					return true
				})
			}
		}
		return true
	})

	if !foundCase {
		t.Fatal(`did not locate case "byspace_stream_timeline" in server.go`)
	}
}
