package server

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var chiefForbiddenStoreCalls = map[string]bool{
	"LoadDaemonConfig":       true,
	"EnsureHomeWorkspaceAt":  true,
	"ListWorkspaces":         true,
	"ListAgents":             true,
	"GetAgent":               true,
	"UpsertAgent":            true,
	"UpdateAgent":            true,
	"SaveDaemonConfig":       true,
	"SaveChiefPreference":    true,
	"RecoverChiefInbox":      true,
	"ListChiefInbox":         true,
	"ReceiveChiefInbox":      true,
	"RecordChiefInboxResult": true,
	"FinishChiefInbox":       true,
	"ClaimChiefInbox":        true,
	"AcknowledgeChiefInbox":  true,
	"DeleteAgent":            true,
}

func chiefBridgeFieldTypeName(expr ast.Expr) string {
	switch typ := expr.(type) {
	case *ast.Ident:
		return typ.Name
	case *ast.SelectorExpr:
		if ident, ok := typ.X.(*ast.Ident); ok {
			return ident.Name + "." + typ.Sel.Name
		}
	case *ast.StarExpr:
		return "*" + chiefBridgeFieldTypeName(typ.X)
	}
	return ""
}

func chiefBridgeSourceViolations(filename string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	var violations []string
	add := func(pos token.Pos, format string, args ...any) {
		position := fset.Position(pos)
		violations = append(violations, position.String()+": "+fmt.Sprintf(format, args...))
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.Ident:
			if n.Name == "Server" || n.Name == "srv" {
				add(n.Pos(), "chief bridge references Server state %q", n.Name)
			}
		case *ast.SelectorExpr:
			if n.Sel != nil && n.Sel.Name == "srv" {
				add(n.Pos(), "chief bridge reaches through .srv")
			}
			if ident, ok := n.X.(*ast.Ident); ok && ident.Name == "store" && n.Sel != nil && chiefForbiddenStoreCalls[n.Sel.Name] {
				add(n.Pos(), "chief bridge calls Store.%s directly", n.Sel.Name)
			}
		case *ast.TypeSpec:
			bridge, ok := n.Type.(*ast.StructType)
			if !ok || n.Name.Name != "chiefBridge" {
				return true
			}
			hostFields := 0
			for _, field := range bridge.Fields.List {
				typeName := chiefBridgeFieldTypeName(field.Type)
				if typeName == "*Server" || typeName == "*store.Store" {
					add(field.Pos(), "chiefBridge stores daemon state %s", typeName)
				}
				for _, name := range field.Names {
					if name.Name == "host" && typeName == "chiefHost" {
						hostFields++
					}
					if name.Name == "srv" {
						add(name.Pos(), "chiefBridge still carries a Server field")
					}
				}
			}
			if hostFields != 1 {
				add(n.Pos(), "chiefBridge must depend on exactly one chiefHost field")
			}
		}
		return true
	})
	return violations, nil
}

func TestChiefBridgeGuardCatchesServerAndStoreAccess(t *testing.T) {
	sample := []byte(`package server

type chiefBridge struct {
	srv *Server
}

func (b *chiefBridge) bad() {
	b.srv.mu.Lock()
	_, _ = store.ListAgents()
}
`)
	violations, err := chiefBridgeSourceViolations("sample.go", sample)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) < 3 {
		t.Fatalf("guard violations = %v, want Server field, .srv access and Store call", violations)
	}
}

func TestChiefBridgeUsesOnlyNarrowHost(t *testing.T) {
	files, err := filepath.Glob("chief*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "chief_host.go" || name == "chief_server.go" {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		violations, err := chiefBridgeSourceViolations(name, src)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, violation := range violations {
			t.Error(violation)
		}
	}
}
