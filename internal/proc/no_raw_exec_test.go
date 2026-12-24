package proc

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// rawExecAllowlist holds the only files allowed to call exec.Command / exec.CommandContext
// directly. internal/proc/proc.go defines the wrappers; every other Windows-compiled file must
// start children through proc.Command / proc.CommandContext so GUI builds set CREATE_NO_WINDOW.
var rawExecAllowlist = map[string]bool{
	"internal/proc/proc.go": true,
}

// TestNoRawExecCommandInWindowsCompiledPackages guards against direct exec.Command /
// exec.CommandContext calls in packages compiled on Windows: in the -H windowsgui desktop binary,
// any child started without proc.Command (CREATE_NO_WINDOW) flashes a black console window.
func TestNoRawExecCommandInWindowsCompiledPackages(t *testing.T) {
	violations, err := rawExecViolationsInTree(filepath.Clean("../.."), rawExecAllowlist)
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range violations {
		t.Error(violation)
	}
}

func rawExecViolationsInTree(root string, allowlist map[string]bool) ([]string, error) {
	fset := token.NewFileSet()
	var violations []string
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		compiled, matchErr := compilesOnWindows(filepath.Dir(path), filepath.Base(path))
		if matchErr != nil {
			return matchErr
		}
		if !compiled {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if allowlist[rel] {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		for _, violation := range rawExecViolations(fset, file) {
			violations = append(violations, rel+":"+violation)
		}
		return nil
	})
	return violations, err
}

// compilesOnWindows applies Go's filename and build-constraint rules. A *_unix.go name is not
// an automatic GOOS suffix, so an untagged file with that name still compiles on Windows.
func compilesOnWindows(dir, base string) (bool, error) {
	ctx := build.Default
	ctx.GOOS = "windows"
	ctx.GOARCH = "amd64"
	ctx.CgoEnabled = false
	return ctx.MatchFile(dir, base)
}

func TestRawExecAllowlistOnlyNamesNecessaryExceptions(t *testing.T) {
	allowed := make([]string, 0, len(rawExecAllowlist))
	for rel := range rawExecAllowlist {
		allowed = append(allowed, rel)
	}
	sort.Strings(allowed)
	want := []string{"internal/proc/proc.go"}
	if !slices.Equal(allowed, want) {
		t.Fatalf("raw exec allowlist = %v, want only the command wrappers in %v", allowed, want)
	}
	root := filepath.Clean("../..")
	fset := token.NewFileSet()
	for _, rel := range allowed {
		path := filepath.Join(root, filepath.FromSlash(rel))
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if violations := rawExecViolations(fset, file); len(violations) == 0 {
			t.Errorf("allowlist entry %s no longer calls raw exec; remove the exception", rel)
		}
	}
}

// TestRawExecGuardDetectsBypassForms feeds sources that bypassed the old substring check to the
// AST guard, so an alias, dot import, comment or function-value reference cannot launch a child
// without CREATE_NO_WINDOW unseen.
func TestRawExecGuardDetectsBypassForms(t *testing.T) {
	bypasses := []struct {
		name   string
		source string
	}{
		{
			name:   "direct",
			source: "package p\nimport \"os/exec\"\nfunc f() { _ = exec.Command(\"x\") }\n",
		},
		{
			name:   "command context",
			source: "package p\nimport \"os/exec\"\nfunc f(ctx context.Context) { _ = exec.CommandContext(ctx, \"x\") }\n",
		},
		{
			name:   "aliased import",
			source: "package p\nimport ex \"os/exec\"\nfunc f() { _ = ex.Command(\"x\") }\n",
		},
		{
			name:   "dot import",
			source: "package p\nimport . \"os/exec\"\nfunc f() { _ = Command(\"x\") }\n",
		},
		{
			name:   "comment between selector",
			source: "package p\nimport \"os/exec\"\nfunc f() { _ = exec./* bypass */Command(\"x\") }\n",
		},
		{
			name:   "parenthesized selector",
			source: "package p\nimport \"os/exec\"\nfunc f() { _ = (exec.Command)(\"x\") }\n",
		},
		{
			name:   "function value",
			source: "package p\nimport \"os/exec\"\nvar launch = exec.Command\n",
		},
		{
			name:   "dot import function value",
			source: "package p\nimport . \"os/exec\"\nvar launch = Command\n",
		},
		{
			name:   "use before local shadow",
			source: "package p\nimport \"os/exec\"\nfunc f() {\n\t_ = exec.Command(\"x\")\n\texec := struct{ Command func(string) }{}\n\t_ = exec\n}\n",
		},
		{
			name:   "use after shadowed block",
			source: "package p\nimport \"os/exec\"\nfunc f() {\n\t{\n\t\texec := struct{ Command func(string) }{}\n\t\t_ = exec.Command(\"x\")\n\t}\n\t_ = exec.Command(\"y\")\n}\n",
		},
		{
			name:   "dot import use after local shadow",
			source: "package p\nimport . \"os/exec\"\nfunc f() {\n\t{\n\t\tCommand := func(string) {}\n\t\tCommand(\"x\")\n\t}\n\tCommand(\"y\")\n}\n",
		},
	}
	for _, tc := range bypasses {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.name+".go", tc.source, 0)
			if err != nil {
				t.Fatalf("parse counterexample: %v", err)
			}
			if violations := rawExecViolations(fset, file); len(violations) == 0 {
				t.Fatalf("guard missed bypass:\n%s", tc.source)
			}
		})
	}

	safe := []struct {
		name   string
		source string
	}{
		{
			name:   "lookpath only",
			source: "package p\nimport \"os/exec\"\nfunc f() { _, _ = exec.LookPath(\"x\") }\n",
		},
		{
			name:   "cmd type only",
			source: "package p\nimport \"os/exec\"\nvar command *exec.Cmd\n",
		},
		{
			name:   "shadowed package name",
			source: "package p\nimport \"os/exec\"\nfunc f() { exec := struct{ Command func(string) }{Command: nil}; _ = exec.Command(\"x\") }\n",
		},
		{
			name:   "shadowed package parameter",
			source: "package p\nimport \"os/exec\"\nfunc f(exec struct{ Command func(string) }) { _ = exec.Command(\"x\") }\n",
		},
		{
			name:   "shadowed package in function literal",
			source: "package p\nimport \"os/exec\"\nfunc f() { _ = func(exec struct{ Command func(string) }) { _ = exec.Command(\"x\") } }\n",
		},
		{
			name:   "shadowed dot import",
			source: "package p\nimport . \"os/exec\"\nfunc f() { Command := func(string) {}; Command(\"x\") }\n",
		},
		{
			name:   "dot import selector field",
			source: "package p\nimport . \"os/exec\"\nfunc f(x struct{ Command func(string) }) { x.Command(\"x\") }\n",
		},
	}
	for _, tc := range safe {
		t.Run("safe "+tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.name+".go", tc.source, 0)
			if err != nil {
				t.Fatalf("parse counterexample: %v", err)
			}
			if violations := rawExecViolations(fset, file); len(violations) != 0 {
				t.Fatalf("guard flagged safe source %v:\n%s", violations, tc.source)
			}
		})
	}
}

func TestRawExecGuardUsesActualWindowsBuildConstraints(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name   string
		prefix string
		want   bool
	}{
		{name: "plain.go", want: true},
		{name: "plain_unix.go", want: true},
		{name: "tagged_unix.go", prefix: "//go:build !windows\n\n", want: false},
		{name: "tagged.go", prefix: "//go:build windows\n\n", want: true},
		{name: "excluded.go", prefix: "//go:build !windows\n\n", want: false},
		{name: "plain_darwin.go", want: false},
		{name: "plain_linux.go", want: false},
		{name: "plain_windows.go", want: true},
		{name: "plain_other.go", want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, tc.name), []byte(tc.prefix+"package p\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := compilesOnWindows(dir, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("compilesOnWindows(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestRawExecGuardChecksUntaggedUnixFiles(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, source string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("launcher_unix.go", "package demo\nimport \"os/exec\"\nfunc launch() { _ = exec.Command(\"x\") }\n")
	write("launcher_windows_unix.go", "//go:build !windows\n\npackage demo\nimport \"os/exec\"\nfunc launchOther() { _ = exec.Command(\"x\") }\n")
	violations, err := rawExecViolationsInTree(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 1 || !strings.HasPrefix(violations[0], "internal/demo/launcher_unix.go:") {
		t.Fatalf("violations = %v, want only untagged internal/demo/launcher_unix.go", violations)
	}
}

// rawExecVisitor uses the parser's identifier resolution to ignore calls through a local value
// that shadows the imported package name or a dot-imported symbol.
type rawExecVisitor struct {
	add       func(ast.Node, string)
	aliases   map[string]bool
	dotImport bool
}

func (v *rawExecVisitor) Visit(node ast.Node) ast.Visitor {
	switch n := node.(type) {
	case *ast.SelectorExpr:
		if id, ok := unparenExpr(n.X).(*ast.Ident); ok && v.aliases[id.Name] && id.Obj == nil {
			if n.Sel.Name == "Command" || n.Sel.Name == "CommandContext" {
				v.add(n, id.Name+"."+n.Sel.Name)
			}
		}
		ast.Walk(v, n.X)
		return nil
	case *ast.Ident:
		if v.dotImport && n.Obj == nil && (n.Name == "Command" || n.Name == "CommandContext") {
			v.add(n, "dot-imported "+n.Name)
		}
	}
	return v
}

func unparenExpr(expr ast.Expr) ast.Expr {
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = paren.X
	}
}

func rawExecViolations(fset *token.FileSet, file *ast.File) []string {
	aliases := map[string]bool{}
	dotImport := false
	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "os/exec" {
			continue
		}
		if imp.Name == nil {
			aliases["exec"] = true
			continue
		}
		switch imp.Name.Name {
		case ".":
			dotImport = true
		case "_":
		default:
			aliases[imp.Name.Name] = true
		}
	}
	if len(aliases) == 0 && !dotImport {
		return nil
	}
	var violations []string
	visitor := &rawExecVisitor{
		aliases:   aliases,
		dotImport: dotImport,
		add: func(node ast.Node, description string) {
			violations = append(violations, fmt.Sprintf("%d uses %s directly; use proc.Command / proc.CommandContext so Windows GUI builds set CREATE_NO_WINDOW", fset.Position(node.Pos()).Line, description))
		},
	}
	ast.Walk(visitor, file)
	return violations
}
