package proc

import (
	"fmt"
	"go/ast"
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
	root := filepath.Clean("../..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		base := filepath.Base(path)
		// Files that only compile on darwin/linux/unix never run on Windows.
		if strings.HasSuffix(base, "_darwin.go") || strings.HasSuffix(base, "_linux.go") || strings.HasSuffix(base, "_unix.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if rawExecAllowlist[rel] {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		for _, violation := range rawExecViolations(fset, file) {
			t.Errorf("%s:%s", rel, violation)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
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
			source: "package p\nfunc f() { exec := struct{ Command func(string) }{Command: nil}; _ = exec.Command(\"x\") }\n",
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
	add := func(node ast.Node, description string) {
		violations = append(violations, fmt.Sprintf("%d uses %s directly; use proc.Command / proc.CommandContext so Windows GUI builds set CREATE_NO_WINDOW", fset.Position(node.Pos()).Line, description))
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.SelectorExpr:
			id, ok := node.X.(*ast.Ident)
			if !ok || !aliases[id.Name] {
				return true
			}
			if node.Sel.Name == "Command" || node.Sel.Name == "CommandContext" {
				add(node, id.Name+"."+node.Sel.Name)
			}
		case *ast.Ident:
			if !dotImport {
				return true
			}
			if node.Name == "Command" || node.Name == "CommandContext" {
				add(node, "dot-imported "+node.Name)
			}
		}
		return true
	})
	return violations
}
