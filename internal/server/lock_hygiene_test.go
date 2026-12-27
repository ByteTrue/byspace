package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Methods that take s.mu themselves. Calling one while s.mu is already held deadlocks the
// caller — Go's mutex is not re-entrant — and the failure mode is a silent stall of the provider
// event loop, not an error.
//
// This exact bug shipped twice: handleEntryCaptureNotification and handleCommandResultNotification
// (notes/013), then attentionIsFocused. A comment was not enough, so it is checked mechanically.
var selfLockingMethods = map[string]bool{
	"markAgentAttention":       true,
	"broadcastAgentAttention":  true,
	"presenceSnapshot":         true,
	"recordConnectionPresence": true,
	// Subscription tables live under Server.mu as well.
	"addLabelSubscriber":      true,
	"removeLabelSubscriber":   true,
	"labelSubscriberCount":    true,
	"markDirectorySyncSink":   true,
	"directorySyncEnabledFor": true,
	"markAgentUnread":         true,
	"setAgentAttention":       true,
	"clearAgentAttention":     true,
	"canMarkUnread":           true,
	"firstMarkableAgent":      true,
	"broadcastAgentUpdate":    true,
	"broadcastSessionMsg":     true,
	// broadcastDirectoryUpdate locks to classify its sinks by cursor capability.
	"broadcastDirectoryUpdate": true,
	// appendSystemErrorRow broadcasts, so it self-locks through broadcastSessionMsg.
	"appendSystemErrorRow":          true,
	"buildAgentSnapshotPayload":     true,
	"applyRelayConfig":              true,
	"ApplyRelayConfig":              true,
	"releaseTerminalSubscriptions":  true,
	"registerTerminalSubscription":  true,
	"servicePeers":                  true,
	"projectForWorkspace":           true,
	"refreshWorkspaceStatusBuckets": true,
	"publishWorkspaceStatusChanges": true,
	"broadcastWorkspaceUpsert":      true,
	"broadcastWorkspaceRecords":     true,
	"workspaceStatus":               true,
	"HasActiveAgentWork":            true,
	"workInProgress":                true,
	"terminalProducedOutputWithin":  true,
	// The schedule runner's turn helpers lock to read and stamp the agent record.
	"runScheduledTurn":   true,
	"scheduledTurnError": true,
	// The PR status poll reads the client list and re-sends workspaces.
	"hasConnections":                    true,
	"notePRStatusConnectionsChanged":    true,
	"notePRStatusWorkspaceTouched":      true,
	"notePRStatusCheckoutChanged":       true,
	"syncPRStatusTargets":               true,
	"broadcastWorkspaceForCwd":          true,
	"storeCheckoutGitRuntimeFromStatus": true,
	"handleTurnCompleted":               true,
	"currentRecordSnapshot":             true,
	"clearAgentPermissionAttention":     true,
	"agentRuntimeState":                 true,
	"currentAgentRecord":                true,
	"probeAgent":                        true,
	"notifyHuman":                       true,
	"recoverOrEscalateAgent":            true,
	"SendPrompt":                        true,
	"promptAgentWithText":               true,
	"adoptExistingAuthor":               true,
	"tryHotSwapProfile":                 true,
	"seedContextFromAgent":              true,
}

// TestNoReentrantServerLocks parses every non-test file in this package and reports a call to a
// self-locking method that appears lexically between `s.mu.Lock()` and `s.mu.Unlock()`.
//
// Lexical rather than flow-sensitive: it cannot see a lock released in another branch, so the
// rule is the conservative one — do not call these inside the locked region at all.
func TestNoReentrantServerLocks(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	fset := token.NewFileSet()
	var violations []string

	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		file, parseErr := parser.ParseFile(fset, path, src, 0)
		if parseErr != nil {
			t.Fatalf("%s: %v", path, parseErr)
		}

		ast.Inspect(file, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				return true
			}
			locked := 0
			ast.Inspect(fn.Body, func(inner ast.Node) bool {
				switch node := inner.(type) {
				case *ast.CallExpr:
					sel, ok := node.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					// s.mu.Lock() / s.mu.Unlock()
					if sel.Sel.Name == "Lock" || sel.Sel.Name == "Unlock" || sel.Sel.Name == "RLock" || sel.Sel.Name == "RUnlock" {
						if isServerMutex(sel) {
							if sel.Sel.Name == "Lock" || sel.Sel.Name == "RLock" {
								locked++
							} else if locked > 0 {
								locked--
							}
							return true
						}
					}
					if locked > 0 && selfLockingMethods[sel.Sel.Name] {
						pos := fset.Position(node.Pos())
						violations = append(violations, pos.String()+" "+fn.Name.Name+" calls "+sel.Sel.Name)
					}
				}
				return true
			})
			return true
		})
	}

	if len(violations) > 0 {
		t.Fatalf("calls to self-locking methods inside a locked region (deadlock):\n  %s",
			strings.Join(violations, "\n  "))
	}
}

// isServerMutex reports whether the call is `s.mu.Lock` — the receiver is `s.mu`, itself a
// selector whose X is the server variable.
func isServerMutex(sel *ast.SelectorExpr) bool {
	mu, ok := sel.X.(*ast.SelectorExpr)
	if !ok || mu.Sel.Name != "mu" {
		return false
	}
	if id, ok := mu.X.(*ast.Ident); ok {
		return id.Name == "s" || id.Name == "server"
	}
	// chiefBridge and other adapters reach the same Server mutex through .srv.
	if srv, ok := mu.X.(*ast.SelectorExpr); ok {
		return srv.Sel.Name == "srv"
	}
	return false
}

// TestNoReentrantStoreCallbackLocks guards against calling store-locking methods (directly or
// transitively via *Server helpers) inside callbacks invoked while store.mu is held.
func TestNoReentrantStoreCallbackLocks(t *testing.T) {
	storeSources := readGoSources(t, filepath.Join("..", "store"))
	serverSources := readGoSources(t, ".")
	if violations := findReentrantStoreCallbackLocks(t, storeSources, serverSources); len(violations) > 0 {
		t.Fatalf("calls that re-enter store.mu inside a store callback (deadlock):\n  %s",
			strings.Join(violations, "\n  "))
	}
}

func TestNoReentrantStoreCallbackLocksDetectsDirectAndTransitiveReentry(t *testing.T) {
	storeSources := map[string]string{
		"store.go": `package store
import "sync"
type Store struct { mu sync.Mutex }
func (s *Store) Save() {
	s.mu.Lock()
	defer s.mu.Unlock()
}
func (s *Store) ReadViaHelper() {
	s.Save()
}
func (s *Store) WithCallback(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}
`,
	}
	serverSources := map[string]string{
		"server.go": `package server
import "github.com/ByteTrue/byspace/internal/store"
type Server struct { store *store.Store }
func (s *Server) touchStore() {
	s.store.ReadViaHelper()
}
func (s *Server) safeAsync() {
	s.store.WithCallback(func() {
		go func() {
			s.store.Save()
		}()
	})
}
func (s *Server) directReentry() {
	s.store.WithCallback(func() {
		s.store.Save()
	})
}
func (s *Server) transitiveReentry() {
	s.store.WithCallback(func() {
		s.touchStore()
	})
}
`,
	}
	violations := findReentrantStoreCallbackLocks(t, storeSources, serverSources)
	joined := strings.Join(violations, "\n")
	if len(violations) != 2 || !strings.Contains(joined, "directReentry") || !strings.Contains(joined, "transitiveReentry") {
		t.Fatalf("got violations = %v, want directReentry and transitiveReentry only", violations)
	}
}

// Domain services embed the shared storeCore and promote their methods onto *Store; the guard must
// keep seeing their locks and cross-domain calls after the split.
func TestNoReentrantStoreCallbackLocksCoversDomainServices(t *testing.T) {
	storeSources := map[string]string{
		"core.go": `package store
import "sync"
type storeCore struct { mu sync.RWMutex }
type AgentStore struct { *storeCore; store *Store }
type ProjectStore struct { *storeCore; store *Store }
type Store struct { *AgentStore; *ProjectStore }
func (a *AgentStore) Save() {
	a.mu.Lock()
	defer a.mu.Unlock()
}
func (a *AgentStore) WithCallback(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn()
}
func (p *ProjectStore) Rebuild() {
	p.store.AgentStore.Save()
}
`,
	}
	serverSources := map[string]string{
		"server.go": `package server
import "github.com/ByteTrue/byspace/internal/store"
type Server struct { store *store.Store }
func (s *Server) rebuildStore() {
	s.store.Rebuild()
}
func (s *Server) directReentry() {
	s.store.WithCallback(func() {
		s.store.Save()
	})
}
func (s *Server) transitiveReentry() {
	s.store.WithCallback(func() {
		s.rebuildStore()
	})
}
`,
	}
	violations := findReentrantStoreCallbackLocks(t, storeSources, serverSources)
	joined := strings.Join(violations, "\n")
	if len(violations) != 2 || !strings.Contains(joined, "directReentry") || !strings.Contains(joined, "transitiveReentry") {
		t.Fatalf("got violations = %v, want domain directReentry and transitiveReentry only", violations)
	}
}

func readGoSources(t *testing.T, dir string) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string, len(paths))
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil {
			t.Fatal(readErr)
		}
		out[p] = string(raw)
	}
	return out
}

func findReentrantStoreCallbackLocks(t *testing.T, storeSources, serverSources map[string]string) []string {
	t.Helper()
	fset := token.NewFileSet()
	storeFiles := parseSourceMap(t, fset, storeSources)
	serverFiles := parseSourceMap(t, fset, serverSources)

	storeDirectLocks := map[string]bool{}
	storeCalls := map[string][]string{}
	// callbackLockingParams maps Store method name -> parameter indices invoked while s.mu is held.
	callbackLockingParams := map[string]map[int]bool{}
	storeLockReceivers := map[string]bool{"Store": true}
	for _, file := range storeFiles {
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			structType, ok := spec.Type.(*ast.StructType)
			if !ok {
				return true
			}
			for _, field := range structType.Fields.List {
				if len(field.Names) != 0 {
					continue
				}
				star, ok := field.Type.(*ast.StarExpr)
				if !ok {
					continue
				}
				if id, ok := star.X.(*ast.Ident); ok && id.Name == "storeCore" {
					storeLockReceivers[spec.Name.Name] = true
				}
			}
			return true
		})
	}

	for _, file := range storeFiles {
		ast.Inspect(file, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !storeLockReceivers[receiverTypeName(fn)] {
				return true
			}
			recvName := receiverIdent(fn)
			funcParams := map[string]int{}
			if fn.Type.Params != nil {
				idx := 0
				for _, field := range fn.Type.Params.List {
					_, isFn := field.Type.(*ast.FuncType)
					if len(field.Names) == 0 {
						idx++
						continue
					}
					for _, name := range field.Names {
						if isFn {
							funcParams[name.Name] = idx
						}
						idx++
					}
				}
			}

			var callees []string
			locked := 0
			hasLock := false
			ast.Inspect(fn.Body, func(inner ast.Node) bool {
				if _, isGo := inner.(*ast.GoStmt); isGo {
					return false
				}
				// `defer s.mu.Unlock()` runs at function return, not at the defer site.
				if _, isDefer := inner.(*ast.DeferStmt); isDefer {
					return false
				}
				call, ok := inner.(*ast.CallExpr)
				if !ok {
					return true
				}
				if locked > 0 {
					callbackName := ""
					if id, ok := call.Fun.(*ast.Ident); ok {
						callbackName = id.Name
					}
					if callbackName != "" {
						if paramIdx, isParam := funcParams[callbackName]; isParam {
							if callbackLockingParams[fn.Name.Name] == nil {
								callbackLockingParams[fn.Name.Name] = map[int]bool{}
							}
							callbackLockingParams[fn.Name.Name][paramIdx] = true
						}
					}
					for _, arg := range call.Args {
						argID, ok := arg.(*ast.Ident)
						if !ok {
							continue
						}
						if paramIdx, isParam := funcParams[argID.Name]; isParam {
							if callbackLockingParams[fn.Name.Name] == nil {
								callbackLockingParams[fn.Name.Name] = map[int]bool{}
							}
							callbackLockingParams[fn.Name.Name][paramIdx] = true
						}
					}
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if isReceiverMutex(sel, recvName) {
					if sel.Sel.Name == "Lock" || sel.Sel.Name == "RLock" {
						hasLock = true
						locked++
					} else if (sel.Sel.Name == "Unlock" || sel.Sel.Name == "RUnlock") && locked > 0 {
						locked--
					}
					return true
				}
				if callee := storeReceiverCallee(sel, recvName); callee != "" {
					callees = append(callees, callee)
				}
				return true
			})
			if hasLock {
				storeDirectLocks[fn.Name.Name] = true
			}
			storeCalls[fn.Name.Name] = append(storeCalls[fn.Name.Name], callees...)
			return false
		})
	}

	storeLockingMethods := computeTransitiveLocks(storeDirectLocks, storeCalls)

	serverDirectStoreLocks := map[string]bool{}
	serverCalls := map[string][]string{}
	type serverMethodBody struct {
		fn       *ast.FuncDecl
		recvName string
	}
	var serverMethods []serverMethodBody

	for _, file := range serverFiles {
		ast.Inspect(file, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !hasReceiverNamed(fn, "Server") {
				return true
			}
			recvName := receiverIdent(fn)
			serverMethods = append(serverMethods, serverMethodBody{fn: fn, recvName: recvName})
			var callees []string
			ast.Inspect(fn.Body, func(inner ast.Node) bool {
				if _, isGo := inner.(*ast.GoStmt); isGo {
					return false
				}
				if lit, isLit := inner.(*ast.FuncLit); isLit && lit.Body != nil {
					return false
				}
				call, ok := inner.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if isStoreSelector(sel.X, recvName) && storeLockingMethods[sel.Sel.Name] {
					serverDirectStoreLocks[fn.Name.Name] = true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == recvName {
					callees = append(callees, sel.Sel.Name)
				}
				return true
			})
			serverCalls[fn.Name.Name] = append(serverCalls[fn.Name.Name], callees...)
			return false
		})
	}

	serverStoreLockCallees := computeTransitiveLocks(serverDirectStoreLocks, serverCalls)

	var violations []string
	for _, item := range serverMethods {
		fn := item.fn
		recvName := item.recvName
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !isStoreSelector(sel.X, recvName) {
				return true
			}
			paramIndices := callbackLockingParams[sel.Sel.Name]
			if len(paramIndices) == 0 {
				return true
			}
			for idx, arg := range call.Args {
				if !paramIndices[idx] {
					continue
				}
				lit, ok := arg.(*ast.FuncLit)
				if !ok || lit.Body == nil {
					continue
				}
				ast.Inspect(lit.Body, func(inner ast.Node) bool {
					if _, isGo := inner.(*ast.GoStmt); isGo {
						return false
					}
					innerCall, ok := inner.(*ast.CallExpr)
					if !ok {
						return true
					}
					innerSel, ok := innerCall.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					if isStoreSelector(innerSel.X, recvName) && storeLockingMethods[innerSel.Sel.Name] {
						pos := fset.Position(innerCall.Pos())
						violations = append(violations, pos.String()+" "+fn.Name.Name+" callback calls store."+innerSel.Sel.Name)
					} else if id, ok := innerSel.X.(*ast.Ident); ok && id.Name == recvName && serverStoreLockCallees[innerSel.Sel.Name] {
						pos := fset.Position(innerCall.Pos())
						violations = append(violations, pos.String()+" "+fn.Name.Name+" callback calls server."+innerSel.Sel.Name)
					}
					return true
				})
			}
			return true
		})
	}
	return violations
}

func parseSourceMap(t *testing.T, fset *token.FileSet, sources map[string]string) []*ast.File {
	t.Helper()
	files := make([]*ast.File, 0, len(sources))
	for name, src := range sources {
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		files = append(files, f)
	}
	return files
}

func hasReceiverNamed(fn *ast.FuncDecl, typeName string) bool {
	return receiverTypeName(fn) == typeName
}

func receiverTypeName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return ""
	}
	t := fn.Recv.List[0].Type
	if star, ok := t.(*ast.StarExpr); ok {
		t = star.X
	}
	id, ok := t.(*ast.Ident)
	if !ok {
		return ""
	}
	return id.Name
}

// storeReceiverCallee returns the called method name when the selector chain is rooted at the
// receiver, including calls routed through the shared Store (s.store.Domain.Method).
func storeReceiverCallee(sel *ast.SelectorExpr, recvName string) string {
	if recvName == "" {
		return ""
	}
	var expr ast.Expr = sel.X
	for {
		switch current := expr.(type) {
		case *ast.Ident:
			if current.Name == recvName {
				return sel.Sel.Name
			}
			return ""
		case *ast.SelectorExpr:
			expr = current.X
		default:
			return ""
		}
	}
}

func receiverIdent(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 || len(fn.Recv.List[0].Names) == 0 {
		return ""
	}
	return fn.Recv.List[0].Names[0].Name
}

func isReceiverMutex(sel *ast.SelectorExpr, recvName string) bool {
	if recvName == "" {
		return false
	}
	mu, ok := sel.X.(*ast.SelectorExpr)
	if !ok || mu.Sel.Name != "mu" {
		return false
	}
	id, ok := mu.X.(*ast.Ident)
	return ok && id.Name == recvName
}

func isStoreSelector(expr ast.Expr, serverRecv string) bool {
	if serverRecv == "" {
		return false
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "store" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == serverRecv
}

func computeTransitiveLocks(direct map[string]bool, calls map[string][]string) map[string]bool {
	result := make(map[string]bool, len(direct))
	for k, v := range direct {
		if v {
			result[k] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for caller, callees := range calls {
			if result[caller] {
				continue
			}
			for _, callee := range callees {
				if result[callee] {
					result[caller] = true
					changed = true
					break
				}
			}
		}
	}
	return result
}
