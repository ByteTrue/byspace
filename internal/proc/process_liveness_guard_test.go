package proc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Process liveness belongs to one seam: internal/proc. daemon and selfupdate both consume it
// rather than keeping their own platform-specific OpenProcess or signal-0 probes.
func TestProcessLivenessHasSingleImplementation(t *testing.T) {
	root := filepath.Clean("../..")
	fset := token.NewFileSet()
	allowed := map[string]bool{
		"internal/proc/process_alive_unix.go":    true,
		"internal/proc/process_alive_windows.go": true,
	}
	var implementations []string
	for _, pkgDir := range []string{"internal/proc", "internal/daemon", "internal/selfupdate"} {
		err := filepath.WalkDir(filepath.Join(root, pkgDir), func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return walkErr
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil {
					continue
				}
				if fn.Name.Name != "ProcessAlive" && fn.Name.Name != "processAlive" {
					continue
				}
				if allowed[rel] {
					implementations = append(implementations, rel)
					continue
				}
				if fn.Name.Name == "ProcessAlive" && delegatesToProcProcessAlive(fn) {
					continue
				}
				t.Errorf("%s declares its own process liveness probe; use proc.ProcessAlive", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(implementations) != len(allowed) {
		t.Fatalf("process liveness implementations = %v, want exactly %v", implementations, allowed)
	}
	windowsPath := filepath.Join(root, "internal/proc/process_alive_windows.go")
	windowsFile, err := parser.ParseFile(fset, windowsPath, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	waitsOnHandle, readsExitCode := false, false
	for _, decl := range windowsFile.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "ProcessAlive" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "WaitForSingleObject":
				waitsOnHandle = true
			case "GetExitCodeProcess":
				readsExitCode = true
			}
			return true
		})
	}
	if !waitsOnHandle {
		t.Fatal("Windows process liveness must wait on a SYNCHRONIZE handle")
	}
	if readsExitCode {
		t.Fatal("Windows process liveness must not infer liveness from an exit code")
	}
}

func delegatesToProcProcessAlive(fn *ast.FuncDecl) bool {
	if fn.Body == nil {
		return false
	}
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if ok && pkg.Name == "proc" && sel.Sel.Name == "ProcessAlive" {
			found = true
			return false
		}
		return true
	})
	return found
}
