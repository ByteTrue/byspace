package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/authz"
)

// TestEveryWSRouteIsClassified pins the invariant that the permission table covers every request
// the dispatcher accepts.
//
// An unclassified type is denied (see authz.allows), which is the safe default but appears as a
// feature mysteriously refusing to run. This test turns that into a build failure with a list,
// so adding a route without classifying it cannot reach a user.
func TestEveryWSRouteIsClassified(t *testing.T) {
	routed := wsRouteTypes(t)
	missing := make([]string, 0, 8)
	for _, messageType := range routed {
		if _, ok := authz.InboundPermission[messageType]; ok {
			continue
		}
		if authz.InboundUnrestricted[messageType] {
			continue
		}
		missing = append(missing, messageType)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("these dispatchable request types have no permission requirement "+
			"and would be denied for everyone; add them to\n"+
			"archive/packages/server/src/server/authorization/operation-permissions.ts and regenerate:\n  %s",
			strings.Join(missing, "\n  "))
	}
}

// TestEveryInboundTableEntryIsDispatchable keeps stale request or event entries from lingering
// in the inbound authorization table after their route is removed or moved outbound.
func TestEveryInboundTableEntryIsDispatchable(t *testing.T) {
	routed := make(map[string]bool)
	for _, messageType := range wsRouteTypes(t) {
		routed[messageType] = true
	}
	var stale []string
	for messageType := range authz.InboundPermission {
		if !routed[messageType] {
			stale = append(stale, messageType)
		}
	}
	for messageType := range authz.InboundUnrestricted {
		if !routed[messageType] {
			stale = append(stale, messageType)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Fatalf("these inbound authorization entries have no dispatchable route (remove them or move events to OutboundPermission):\n  %s", strings.Join(stale, "\n  "))
	}
}

// TestEveryOutboundMessageTypeIsClassified pins the same fail-closed contract as
// TestEveryWSRouteIsClassified for session messages the daemon sends. An unclassified outbound
// message is denied for every principal, including the owner, and is easy to miss because the
// table is maintained separately from each send site.
func TestEveryOutboundMessageTypeIsClassified(t *testing.T) {
	emitted := emittedSessionMessageTypes(t)
	var missing []string
	for _, messageType := range emitted {
		if _, ok := authz.OutboundPermission[messageType]; ok {
			continue
		}
		if authz.OutboundUnrestricted[messageType] {
			continue
		}
		missing = append(missing, messageType)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Fatalf("these outbound session message types have no permission classification and would be dropped for everyone; add them to internal/authz/table.go:\n  %s", strings.Join(missing, "\n  "))
	}
}

func emittedSessionMessageTypes(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	pkg, err := parser.ParseDir(fset, ".", func(info fs.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	argIndex := map[string]int{
		"sendSessionMsg":                  2,
		"writeSessionMsg":                 2,
		"broadcastSessionMsg":             0,
		"broadcastSessionMsgContext":      1,
		"broadcastDirectoryUpdate":        0,
		"broadcastDirectoryUpdateContext": 1,
	}
	messageLiteral := regexp.MustCompile(`^[a-z][a-z0-9_.\-/]*$`)
	seen := make(map[string]bool)
	for _, file := range pkg["server"].Files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			index, ok := argIndex[selector.Sel.Name]
			if !ok || len(call.Args) <= index {
				return true
			}
			literal, ok := call.Args[index].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(literal.Value)
			if err != nil || !messageLiteral.MatchString(value) {
				return true
			}
			seen[value] = true
			return true
		})
	}
	out := make([]string, 0, len(seen))
	for messageType := range seen {
		out = append(out, messageType)
	}
	sort.Strings(out)
	return out
}

// wsRouteTypes extracts the message types the dispatcher accepts.
func wsRouteTypes(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "server.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	stringCase := regexp.MustCompile(`^"[a-z][a-z0-9_.\-/]*"$`)
	var out []string

	ast.Inspect(file, func(n ast.Node) bool {
		fn, ok := n.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "handleSessionMessage" {
			return true
		}
		ast.Inspect(fn.Body, func(inner ast.Node) bool {
			clause, ok := inner.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range clause.List {
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING || !stringCase.MatchString(lit.Value) {
					continue
				}
				if value, unquoteErr := strconv.Unquote(lit.Value); unquoteErr == nil {
					out = append(out, value)
				}
			}
			return true
		})
		return true
	})
	return out
}
