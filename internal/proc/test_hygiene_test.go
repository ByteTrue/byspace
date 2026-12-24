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
		absDir := filepath.Join(root, pkgDir)
		entries, err := os.ReadDir(absDir)
		if err != nil {
			t.Fatal(err)
		}
		funcVars := map[string]bool{}
		var testFiles []string
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			path := filepath.Join(absDir, entry.Name())
			if strings.HasSuffix(entry.Name(), "_test.go") {
				testFiles = append(testFiles, path)
				continue
			}
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				t.Fatalf("%s: %v", path, parseErr)
			}
			for _, name := range packageFunctionVars(file) {
				funcVars[name] = true
			}
		}
		for _, path := range testFiles {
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

func TestProcHasNoPackageLevelFunctionVars(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, filepath.Join(".", entry.Name()), nil, 0)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		if vars := packageFunctionVars(file); len(vars) > 0 {
			t.Errorf("%s declares package-level function vars %v; use an explicit adapter struct", entry.Name(), vars)
		}
	}
}

func packageFunctionVars(file *ast.File) []string {
	var names []string
	for _, decl := range file.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || !isFunctionVarSpec(vs) {
				continue
			}
			for _, name := range vs.Names {
				names = append(names, name.Name)
			}
		}
	}
	return names
}

func isFunctionVarSpec(vs *ast.ValueSpec) bool {
	if _, isFunc := vs.Type.(*ast.FuncType); isFunc {
		return true
	}
	for _, value := range vs.Values {
		switch v := value.(type) {
		case *ast.FuncLit, *ast.SelectorExpr:
			return true
		case *ast.Ident:
			switch v.Name {
			case "true", "false", "nil", "iota":
			default:
				return true
			}
		}
	}
	return false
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
