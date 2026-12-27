package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// State locks must not be held across calls into another module, disk I/O, socket
// writes or broadcasts. The historical guard only knew about self-locking methods
// under s.mu; this guard follows the actual lock scopes and reports the concrete
// call that holds them.
//
// The allowlist below records the violations that still exist on this branch.
// They cover remaining runtime and restart checks, and the provider
// publication lock that still serializes announcements with invalidation. New
// violations outside this list fail the test; removing a fix without updating
// the allowlist also fails because stale entries are reported.
var lockedIOAllowlist = map[string]string{
	"runtime_services.go:broadcastProviderSnapshot:s.broadcastSessionMsg":      "provider publication ordering lock currently serializes announcement with invalidation",
	"update_watcher.go:commitIdleRestart:s.nonAgentWorkInProgressLocked":       "idle-restart admission check reads terminal activity while scanning non-agent work; terminal ownership is a separate ticket",
	"update_watcher.go:commitIdleRestart:s.terminalProducedOutputWithinLocked": "idle-restart admission check reads terminal output under s.mu; terminal ownership is a separate ticket",
}

type lockIOCall struct {
	File       string
	Line       int
	Function   string
	Lock       string
	Call       string
	Categories string
}

func (c lockIOCall) key() string {
	return c.File + ":" + c.Function + ":" + c.Call
}

type lockIOFunc struct {
	key, name, recvType, recvName, pkg, file string
	fn                                       *ast.FuncDecl
	direct, calls                            map[string]bool
}

type lockIOFrame struct {
	path     string
	deferred bool
}

type lockIOState struct {
	stack []lockIOFrame
}

func (st *lockIOState) clone() *lockIOState {
	return &lockIOState{stack: append([]lockIOFrame(nil), st.stack...)}
}

func (st *lockIOState) active() string {
	seen := map[string]bool{}
	var paths []string
	for _, frame := range st.stack {
		if !seen[frame.path] {
			seen[frame.path] = true
			paths = append(paths, frame.path)
		}
	}
	sort.Strings(paths)
	return strings.Join(paths, "+")
}

func (st *lockIOState) acquire(path string) {
	st.stack = append(st.stack, lockIOFrame{path: path})
}

func (st *lockIOState) release(path string) {
	for i := len(st.stack) - 1; i >= 0; i-- {
		if st.stack[i].path == path {
			if !st.stack[i].deferred {
				st.stack = append(st.stack[:i], st.stack[i+1:]...)
			}
			return
		}
	}
}

func (st *lockIOState) deferUnlock(path string) {
	for i := len(st.stack) - 1; i >= 0; i-- {
		if st.stack[i].path == path {
			st.stack[i].deferred = true
			return
		}
	}
}

func mergeLockIOStates(a, b *lockIOState) *lockIOState {
	seen := map[string]bool{}
	out := &lockIOState{}
	for _, state := range []*lockIOState{a, b} {
		for _, frame := range state.stack {
			if seen[frame.path] {
				continue
			}
			seen[frame.path] = true
			out.stack = append(out.stack, lockIOFrame{path: frame.path, deferred: frame.deferred})
		}
	}
	sort.Slice(out.stack, func(i, j int) bool { return out.stack[i].path < out.stack[j].path })
	return out
}

func lockIOCallPath(call *ast.CallExpr) (string, string) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	op := sel.Sel.Name
	if op != "Lock" && op != "RLock" && op != "Unlock" && op != "RUnlock" {
		return "", ""
	}
	return lockIOExprPath(sel.X), op
}

func lockIOExprPath(expr ast.Expr) string {
	switch node := expr.(type) {
	case *ast.Ident:
		return node.Name
	case *ast.SelectorExpr:
		base := lockIOExprPath(node.X)
		if base == "" {
			return ""
		}
		return base + "." + node.Sel.Name
	case *ast.IndexExpr:
		return lockIOExprPath(node.X) + "[]"
	case *ast.CallExpr:
		return lockIOExprPath(node.Fun) + "()"
	case *ast.StarExpr:
		return "*" + lockIOExprPath(node.X)
	}
	return ""
}

var lockIODiskOSCalls = map[string]bool{
	"ReadFile": true, "WriteFile": true, "Remove": true, "RemoveAll": true, "Rename": true,
	"MkdirAll": true, "Mkdir": true, "Open": true, "OpenFile": true, "Create": true, "Stat": true,
	"Lstat": true, "ReadDir": true, "Readlink": true, "Chmod": true, "Symlink": true,
	"MkdirTemp": true, "CreateTemp": true, "Truncate": true,
}

func lockIODomainLockField(name string) bool {
	if !strings.HasSuffix(name, "Mu") && !strings.HasSuffix(name, "Mutex") {
		return false
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "providercatalog") {
		return true
	}
	for _, word := range []string{"directory", "label", "tunnel", "subscri"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func lockIOIsTargetLock(path, recvType, pkg string, aliases map[string]bool) bool {
	if aliases[path] {
		return true
	}
	if (recvType == "Server" || recvType == "agentCredentialStore") && (path == "s.mu" || path == "server.mu") {
		return true
	}
	if strings.HasPrefix(path, "s.") {
		field := strings.TrimPrefix(path, "s.")
		if !strings.Contains(field, ".") && lockIODomainLockField(field) {
			return true
		}
	}
	if strings.Contains(path, ".srv.") {
		parts := strings.Split(path, ".")
		for _, part := range parts {
			if part == "mu" || lockIODomainLockField(part) {
				return true
			}
		}
	}
	if recvType == "checkoutTracker" && (path == "t.mu" || path == "tracker.mu") {
		return true
	}
	if recvType == "serialQueue" && (path == "q.mu" || path == "queue.mu") {
		return true
	}
	if pkg == "directorysync" && recvType == "Service" && path == "s.mu" {
		return true
	}
	if recvType == "tunnelExposureManager" && path == "m.mu" {
		return true
	}
	last := path
	if i := strings.LastIndex(path, "."); i >= 0 {
		last = path[i+1:]
	}
	return lockIODomainLockField(last)
}

func lockIODirectHazards(call *ast.CallExpr) map[string]bool {
	out := map[string]bool{}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return out
	}
	name := sel.Sel.Name
	recv := lockIOExprPath(sel.X)
	if recv == "store" || strings.HasSuffix(recv, ".store") {
		out["store"] = true
	}
	if strings.HasSuffix(recv, ".session") || recv == "session" || recv == "sess" ||
		recv == "providerSession" || recv == "agentSession" || recv == "terminalSession" {
		out["session"] = true
	}
	if recv == "os" && lockIODiskOSCalls[name] {
		out["disk"] = true
	}
	if recv == "home" && name == "WriteAtomic" {
		out["disk"] = true
	}
	if strings.HasSuffix(recv, "terminal") &&
		(strings.HasPrefix(name, "SavePersisted") || strings.HasPrefix(name, "LoadPersisted")) {
		out["disk"] = true
	}
	if name == "SendText" || name == "SendBinary" || name == "sendSessionMsg" || name == "sendLabelFrame" {
		out["network send"] = true
	}
	if strings.HasPrefix(name, "broadcast") || strings.HasPrefix(name, "publish") {
		out["broadcast"] = true
	}
	if strings.HasPrefix(name, "send") && strings.HasSuffix(recv, ".srv") {
		out["network send"] = true
	}
	return out
}

func lockIOTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch node := expr.(type) {
	case *ast.Ident:
		return node.Name
	case *ast.IndexExpr:
		return lockIOTypeName(node.X)
	}
	return ""
}

// findLockedIOCalls parses sources (file name -> contents) and returns every
// call that would run while a state lock is held. It is deliberately lexical
// about the lock scope, but follows returns out of early-unlock branches so a
// snapshot-and-unlock helper is not mistaken for a held lock, and it follows
// synchronous method calls transitively (for example fileStamp -> os.Stat).
func findLockedIOCalls(t *testing.T, sources map[string]string) []lockIOCall {
	t.Helper()
	fset := token.NewFileSet()
	var funcs []*lockIOFunc
	plainByName := map[string][]*lockIOFunc{}
	methodByPkgType := map[string]*lockIOFunc{}

	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		file, err := parser.ParseFile(fset, name, sources[name], 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			recvType, recvName := "", ""
			if fn.Recv != nil && len(fn.Recv.List) > 0 {
				recvType = lockIOTypeName(fn.Recv.List[0].Type)
				if len(fn.Recv.List[0].Names) > 0 {
					recvName = fn.Recv.List[0].Names[0].Name
				}
			}
			info := &lockIOFunc{
				key:      file.Name.Name + ":" + recvType + "." + fn.Name.Name,
				name:     fn.Name.Name,
				recvType: recvType,
				recvName: recvName,
				pkg:      file.Name.Name,
				file:     name,
				fn:       fn,
				direct:   map[string]bool{},
				calls:    map[string]bool{},
			}
			funcs = append(funcs, info)
			if recvType == "" {
				plainByName[fn.Name.Name] = append(plainByName[fn.Name.Name], info)
			} else {
				methodByPkgType[file.Name.Name+":"+recvType+"."+fn.Name.Name] = info
			}
		}
	}

	methodKey := func(pkg, recvType, name string) string {
		return pkg + ":" + recvType + "." + name
	}
	resolveReceiverMethod := func(info *lockIOFunc, sel *ast.SelectorExpr) string {
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == info.recvName && info.recvType != "" {
			return methodKey(info.pkg, info.recvType, sel.Sel.Name)
		}
		if strings.HasSuffix(lockIOExprPath(sel.X), ".srv") {
			return methodKey(info.pkg, "Server", sel.Sel.Name)
		}
		return ""
	}

	for _, info := range funcs {
		ast.Inspect(info.fn.Body, func(node ast.Node) bool {
			if _, isGo := node.(*ast.GoStmt); isGo {
				return false
			}
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			for category := range lockIODirectHazards(call) {
				info.direct[category] = true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if target := resolveReceiverMethod(info, sel); target != "" {
					info.calls[target] = true
				}
			}
			if id, ok := call.Fun.(*ast.Ident); ok {
				info.calls["func:"+id.Name] = true
			}
			return true
		})
	}

	hazards := map[string]map[string]bool{}
	var collectHazards func(info *lockIOFunc, seen map[string]bool) map[string]bool
	collectHazards = func(info *lockIOFunc, seen map[string]bool) map[string]bool {
		if cached, ok := hazards[info.key]; ok {
			return cached
		}
		if seen[info.key] {
			return nil
		}
		seen[info.key] = true
		found := map[string]bool{}
		for category := range info.direct {
			found[category] = true
		}
		for callee := range info.calls {
			var targets []*lockIOFunc
			if strings.HasPrefix(callee, "func:") {
				for _, target := range plainByName[strings.TrimPrefix(callee, "func:")] {
					if target.pkg == info.pkg {
						targets = append(targets, target)
					}
				}
			} else if target := methodByPkgType[callee]; target != nil {
				targets = append(targets, target)
			}
			for _, target := range targets {
				for category := range collectHazards(target, seen) {
					found[category] = true
				}
			}
		}
		hazards[info.key] = found
		return found
	}
	for _, info := range funcs {
		collectHazards(info, map[string]bool{})
	}

	var violations []lockIOCall
	for _, info := range funcs {
		aliases := map[string]bool{}
		labelLocks := map[string]bool{}
		trackLabelLocks := func(receiver string) {
			aliases[receiver+".mu"] = true
			labelLocks[receiver+".mu"] = true
			labelLocks[receiver+".ops"] = true
			labelLocks[receiver+".queue.mu"] = true
		}
		if info.recvType == "workspaceLabelService" {
			trackLabelLocks(info.recvName)
		}
		if info.recvType == "Server" {
			trackLabelLocks(info.recvName + ".workspaceLabels")
		}
		ast.Inspect(info.fn.Body, func(node ast.Node) bool {
			assign, ok := node.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for i, rhs := range assign.Rhs {
				if i >= len(assign.Lhs) {
					continue
				}
				id, ok := assign.Lhs[i].(*ast.Ident)
				if !ok {
					continue
				}
				if ref, ok := rhs.(*ast.UnaryExpr); ok && ref.Op == token.AND && strings.HasSuffix(lockIOExprPath(ref.X), ".workspaceLabels") {
					trackLabelLocks(id.Name)
				}
				call, ok := rhs.(*ast.CallExpr)
				if !ok {
					continue
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if ok && sel.Sel.Name == "diffDeliveryLock" {
					aliases[id.Name] = true
				}
			}
			return true
		})

		lockCall := func(call *ast.CallExpr) (string, string) {
			path, op := lockIOCallPath(call)
			if path == "" || (!labelLocks[path] && !lockIOIsTargetLock(path, info.recvType, info.pkg, aliases)) {
				return "", ""
			}
			return path, op
		}
		checkCall := func(call *ast.CallExpr, state *lockIOState) {
			if len(state.stack) == 0 {
				return
			}
			categories := map[string]bool{}
			for category := range lockIODirectHazards(call) {
				categories[category] = true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if target := resolveReceiverMethod(info, sel); target != "" {
					for category := range hazards[target] {
						categories[category] = true
					}
				}
			}
			if id, ok := call.Fun.(*ast.Ident); ok {
				for _, target := range plainByName[id.Name] {
					if target.pkg != info.pkg {
						continue
					}
					for category := range hazards[target.key] {
						categories[category] = true
					}
				}
			}
			// Label state and serializer locks are ordinary state locks: store I/O, network
			// writes and broadcasts all have to run outside them, on the serial owner.
			if len(categories) == 0 {
				return
			}
			list := make([]string, 0, len(categories))
			for category := range categories {
				list = append(list, category)
			}
			sort.Strings(list)
			violations = append(violations, lockIOCall{
				File:       info.file,
				Line:       fset.Position(call.Pos()).Line,
				Function:   info.name,
				Lock:       state.active(),
				Call:       lockIOExprPath(call.Fun),
				Categories: strings.Join(list, ","),
			})
		}

		var visitExpr func(ast.Node, *lockIOState)
		var visitStmts func([]ast.Stmt, *lockIOState) bool
		var visitStmt func(ast.Stmt, *lockIOState) bool

		visitStmts = func(list []ast.Stmt, state *lockIOState) bool {
			for _, stmt := range list {
				if visitStmt(stmt, state) {
					return true
				}
			}
			return false
		}
		visitStmt = func(stmt ast.Stmt, state *lockIOState) bool {
			switch node := stmt.(type) {
			case *ast.BlockStmt:
				return visitStmts(node.List, state)
			case *ast.ExprStmt:
				if call, ok := node.X.(*ast.CallExpr); ok {
					if path, op := lockCall(call); path != "" {
						if op == "Lock" || op == "RLock" {
							state.acquire(path)
						} else {
							state.release(path)
						}
						return false
					}
				}
				visitExpr(node.X, state)
				return false
			case *ast.AssignStmt:
				for _, expr := range node.Rhs {
					visitExpr(expr, state)
				}
				for _, expr := range node.Lhs {
					visitExpr(expr, state)
				}
				return false
			case *ast.ReturnStmt:
				for _, expr := range node.Results {
					visitExpr(expr, state)
				}
				return true
			case *ast.DeferStmt:
				if path, op := lockCall(node.Call); path != "" && (op == "Unlock" || op == "RUnlock") {
					state.deferUnlock(path)
				}
				return false
			case *ast.GoStmt:
				return false
			case *ast.IfStmt:
				if node.Init != nil {
					visitStmt(node.Init, state)
				}
				visitExpr(node.Cond, state)
				bodyState := state.clone()
				bodyReturns := visitStmts(node.Body.List, bodyState)
				elseState := state.clone()
				elseReturns := false
				if node.Else != nil {
					if block, ok := node.Else.(*ast.BlockStmt); ok {
						elseReturns = visitStmts(block.List, elseState)
					} else if nested, ok := node.Else.(*ast.IfStmt); ok {
						elseReturns = visitStmt(nested, elseState)
					}
				}
				switch {
				case bodyReturns && elseReturns:
					return true
				case bodyReturns:
					*state = *elseState
				case elseReturns:
					*state = *bodyState
				default:
					*state = *mergeLockIOStates(bodyState, elseState)
				}
				return false
			case *ast.ForStmt:
				if node.Init != nil {
					visitStmt(node.Init, state)
				}
				visitExpr(node.Cond, state)
				if node.Post != nil {
					visitStmt(node.Post, state)
				}
				visitStmts(node.Body.List, state.clone())
				return false
			case *ast.RangeStmt:
				visitExpr(node.X, state)
				visitExpr(node.Key, state)
				visitExpr(node.Value, state)
				visitStmts(node.Body.List, state.clone())
				return false
			case *ast.SwitchStmt:
				if node.Init != nil {
					visitStmt(node.Init, state)
				}
				visitExpr(node.Tag, state)
				for _, clause := range node.Body.List {
					visitStmt(clause, state.clone())
				}
				return false
			case *ast.TypeSwitchStmt:
				if node.Init != nil {
					visitStmt(node.Init, state)
				}
				if node.Assign != nil {
					visitStmt(node.Assign, state)
				}
				for _, clause := range node.Body.List {
					visitStmt(clause, state.clone())
				}
				return false
			case *ast.CaseClause:
				for _, expr := range node.List {
					visitExpr(expr, state)
				}
				visitStmts(node.Body, state)
				return false
			case *ast.SelectStmt:
				for _, clause := range node.Body.List {
					visitStmt(clause, state.clone())
				}
				return false
			case *ast.CommClause:
				if node.Comm != nil {
					visitStmt(node.Comm, state)
				}
				visitStmts(node.Body, state)
				return false
			case *ast.LabeledStmt:
				return visitStmt(node.Stmt, state)
			case *ast.IncDecStmt:
				visitExpr(node.X, state)
				return false
			case *ast.SendStmt:
				visitExpr(node.Chan, state)
				visitExpr(node.Value, state)
				return false
			case *ast.DeclStmt:
				if gen, ok := node.Decl.(*ast.GenDecl); ok {
					for _, spec := range gen.Specs {
						if values, ok := spec.(*ast.ValueSpec); ok {
							for _, value := range values.Values {
								visitExpr(value, state)
							}
						}
					}
				}
				return false
			}
			return false
		}
		visitExpr = func(node ast.Node, state *lockIOState) {
			if node == nil {
				return
			}
			switch typed := node.(type) {
			case *ast.FuncLit:
				if typed.Body != nil {
					visitStmts(typed.Body.List, state.clone())
				}
			case *ast.CallExpr:
				if path, op := lockCall(typed); path != "" {
					if op == "Lock" || op == "RLock" {
						state.acquire(path)
					} else {
						state.release(path)
					}
					return
				}
				checkCall(typed, state)
				for _, arg := range typed.Args {
					visitExpr(arg, state)
				}
				visitExpr(typed.Fun, state)
			case *ast.SelectorExpr:
				visitExpr(typed.X, state)
			case *ast.IndexExpr:
				visitExpr(typed.X, state)
				visitExpr(typed.Index, state)
			case *ast.BinaryExpr:
				visitExpr(typed.X, state)
				visitExpr(typed.Y, state)
			case *ast.UnaryExpr:
				visitExpr(typed.X, state)
			case *ast.ParenExpr:
				visitExpr(typed.X, state)
			case *ast.CompositeLit:
				for _, elt := range typed.Elts {
					visitExpr(elt, state)
				}
			case *ast.KeyValueExpr:
				visitExpr(typed.Key, state)
				visitExpr(typed.Value, state)
			case *ast.SliceExpr:
				visitExpr(typed.X, state)
				visitExpr(typed.Low, state)
				visitExpr(typed.High, state)
				visitExpr(typed.Max, state)
			case *ast.TypeAssertExpr:
				visitExpr(typed.X, state)
			case *ast.StarExpr:
				visitExpr(typed.X, state)
			}
		}
		visitStmts(info.fn.Body.List, &lockIOState{})
	}

	sort.Slice(violations, func(i, j int) bool {
		if violations[i].File != violations[j].File {
			return violations[i].File < violations[j].File
		}
		if violations[i].Line != violations[j].Line {
			return violations[i].Line < violations[j].Line
		}
		return violations[i].Call < violations[j].Call
	})
	return violations
}

func readGoSourcesForLockGuard(t *testing.T, dir string) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(path)] = string(raw)
	}
	return out
}

func TestLockedIOGuardDetectsCounterexamples(t *testing.T) {
	sources := map[string]string{
		"server.go": `package server
type agentCredentialStore struct { mu sync.Mutex }
func (s *agentCredentialStore) badCredential() {
 s.mu.Lock()
 defer s.mu.Unlock()
 _, _ = os.ReadFile("x")
 _ = home.WriteAtomic("x", nil, 0600)
}
type session interface { Status() string }
type store interface { UpsertAgent() error }
type managedAgent struct { session session }
type frameSink interface { SendText() error }
type Server struct {
	mu sync.Mutex
	providerCatalogMu sync.Mutex
	providerCatalogPublishMu sync.Mutex
	directorySubscriptionsMu sync.Mutex
	labelSubscribersMu sync.Mutex
	tunnelSubscriptionsMu sync.Mutex
	diffDeliveryLocks [256]sync.Mutex
	agents map[string]*managedAgent
	store store
	diffSent map[string]map[string]uint64
}
func (s *Server) diffDeliveryLock(id string) *sync.Mutex { return &s.diffDeliveryLocks[0] }
func (s *Server) storeCall() { _ = s.store.UpsertAgent() }
func (s *Server) sessionCall() { _ = s.agents["a"].session.Status() }
func (s *Server) diskCall() { _ = os.WriteFile("x", nil, 0600) }
func (s *Server) sendCall(sink frameSink) { _ = sink.SendText() }
func (s *Server) broadcastCall() { s.broadcastSomething() }
func (s *Server) badServerMu(sink frameSink) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storeCall()
	_ = s.agents["a"].session.Status()
	_ = os.Remove("x")
	_ = sink.SendText()
	s.broadcastCall()
}
func (s *Server) badProviderCatalogMu() {
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	_ = os.WriteFile("x", nil, 0600)
}
func (s *Server) badProviderCatalogPublishMu() {
	s.providerCatalogPublishMu.Lock()
	defer s.providerCatalogPublishMu.Unlock()
	s.broadcastCall()
}
func (s *Server) badDirectoryMu() {
	s.directorySubscriptionsMu.Lock()
	defer s.directorySubscriptionsMu.Unlock()
	s.storeCall()
}
func (s *Server) badLabelMu() {
	s.labelSubscribersMu.Lock()
	defer s.labelSubscribersMu.Unlock()
	s.sessionCall()
}
func (s *Server) badTunnelMu(sink frameSink) {
	s.tunnelSubscriptionsMu.Lock()
	defer s.tunnelSubscriptionsMu.Unlock()
	_ = sink.SendText()
}
func (s *Server) badStripeMu(sink frameSink) {
	mu := s.diffDeliveryLock("sub")
	mu.Lock()
	defer mu.Unlock()
	_ = sink.SendText()
}
type checkoutTracker struct { mu sync.Mutex }
func (t *checkoutTracker) badTrackerMu(sink frameSink) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = sink.SendText()
}
type chiefBridge struct { srv *Server }
func (b *chiefBridge) badChief() {
	b.srv.mu.Lock()
	defer b.srv.mu.Unlock()
	b.srv.store.UpsertAgent()
}
`,
		"service.go": `package directorysync
type Service struct { mu sync.Mutex }
func (s *Service) bad() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.Remove("x")
}
`,
		"tunnel.go": `package server
type tunnelExposureManager struct { mu sync.Mutex }
func (m *tunnelExposureManager) bad(sink frameSink) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_ = sink.SendText()
}
`,
	}
	violations := findLockedIOCalls(t, sources)
	got := map[string]lockIOCall{}
	for _, violation := range violations {
		got[violation.Function+":"+violation.Call] = violation
	}
	want := map[string][]string{
		"badCredential:os.ReadFile":                   {"disk"},
		"badCredential:home.WriteAtomic":              {"disk"},
		"badServerMu:s.storeCall":                     {"store"},
		"badServerMu:os.Remove":                       {"disk"},
		"badServerMu:sink.SendText":                   {"network send"},
		"badServerMu:s.broadcastCall":                 {"broadcast"},
		"badProviderCatalogMu:os.WriteFile":           {"disk"},
		"badProviderCatalogPublishMu:s.broadcastCall": {"broadcast"},
		"badDirectoryMu:s.storeCall":                  {"store"},
		"badLabelMu:s.sessionCall":                    {"session"},
		"badTunnelMu:sink.SendText":                   {"network send"},
		"badStripeMu:sink.SendText":                   {"network send"},
		"badTrackerMu:sink.SendText":                  {"network send"},
		"badChief:b.srv.store.UpsertAgent":            {"store"},
		"bad:os.Remove":                               {"disk"},
		"bad:sink.SendText":                           {"network send"},
	}
	for key, categories := range want {
		violation, ok := got[key]
		if !ok {
			t.Fatalf("missing violation %q; got %#v", key, got)
		}
		if violation.Categories != strings.Join(categories, ",") {
			t.Fatalf("%s categories = %q, want %q", key, violation.Categories, strings.Join(categories, ","))
		}
	}
	// The server fixture also has a direct provider-session call inside s.mu.
	foundSession := false
	for _, violation := range violations {
		if violation.Function == "badServerMu" && violation.Categories == "session" && strings.Contains(violation.Call, ".session") {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatalf("missing direct provider-session violation in s.mu; got %#v", violations)
	}
}

func TestLockedIOGuardTreatsLabelOperationSerializerAsStateLock(t *testing.T) {
	sources := map[string]string{
		"labels.go": `package server
type serialQueue struct { mu sync.Mutex }
func (q *serialQueue) enqueue(fn func()) { fn() }
func (q *serialQueue) badDisk() {
	q.mu.Lock()
	defer q.mu.Unlock()
	_ = os.Remove("x")
}
type workspaceLabelService struct { mu, ops sync.Mutex; queue *serialQueue }
type Server struct { workspaceLabels workspaceLabelService; store store }
func (s *Server) queueRead() {
	s.workspaceLabels.mu.Lock()
	defer s.workspaceLabels.mu.Unlock()
	s.store.LoadLabelCatalog()
}
func (queue *workspaceLabelService) queueSend(item workspaceLabelOutbound) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	item.sendLabelFrame(ctx, sink)
}
func (s *Server) aliasedQueueWrite() {
	stream := &s.workspaceLabels
	stream.ops.Lock()
	stream.mu.Lock()
	s.store.UpdateLabel()
	stream.mu.Unlock()
	stream.ops.Unlock()
}
func (s *Server) opsOnlyStoreRead() {
	stream := &s.workspaceLabels
	stream.ops.Lock()
	defer stream.ops.Unlock()
	s.store.LoadLabelCatalog()
}
func (s *Server) queueLockRead() {
	stream := &s.workspaceLabels
	stream.queue.mu.Lock()
	defer stream.queue.mu.Unlock()
	s.store.LoadLabelCatalog()
}
func (s *Server) sendBeforeCommitRelease() {
	stream := &s.workspaceLabels
	stream.ops.Lock()
	defer stream.ops.Unlock()
	s.sendSessionMsg(ctx, sink, "workspace.label.update", payload)
}
func (s *Server) serializeThenDeliver() {
	stream := &s.workspaceLabels
	stream.ops.Lock()
	s.store.LoadLabelCatalog()
	stream.mu.Lock()
	stream.queue = nil
	stream.mu.Unlock()
	stream.ops.Unlock()
	s.sendSessionMsg(ctx, sink, "workspace.label.update", payload)
}
func (s *Server) queuedOwnerRunsIOOutsideStateLock() {
	stream := &s.workspaceLabels
	stream.queue.enqueue(func() {
		s.store.LoadLabelCatalog()
		s.broadcastSomething()
		stream.mu.Lock()
		stream.queue = nil
		stream.mu.Unlock()
	})
}
func (s *Server) stateLockHeldAroundQueuedClosure() {
	stream := &s.workspaceLabels
	stream.mu.Lock()
	defer stream.mu.Unlock()
	stream.queue.enqueue(func() { s.store.LoadLabelCatalog() })
}`,
	}
	var got []string
	for _, violation := range findLockedIOCalls(t, sources) {
		got = append(got, violation.Function+":"+violation.Categories)
	}
	sort.Strings(got)
	const want = "aliasedQueueWrite:store,badDisk:disk,opsOnlyStoreRead:store,queueLockRead:store,queueRead:store,queueSend:network send,sendBeforeCommitRelease:network send,serializeThenDeliver:store,stateLockHeldAroundQueuedClosure:store"
	if strings.Join(got, ",") != want {
		t.Fatalf("label lock violations = %v, want %s", got, want)
	}
}

func TestLockedIOGuardAllowsSnapshotThenUnlock(t *testing.T) {
	sources := map[string]string{
		"server.go": `package server
type Server struct {
	mu sync.Mutex
	providerCatalogMu sync.Mutex
	labelSubscribersMu sync.Mutex
	tunnelSubscriptionsMu sync.Mutex
	diffDeliveryLocks [256]sync.Mutex
	connections map[int]bool
	labelSubscribers map[int]bool
	tunnelSubscriptions map[int]bool
}
func (s *Server) diffDeliveryLock(id string) *sync.Mutex { return &s.diffDeliveryLocks[0] }
func (s *Server) snapshotThenUnlock(sink frameSink) {
	s.mu.Lock()
	var targets []int
	for id := range s.labelSubscribers {
		if s.connections[id] {
			targets = append(targets, id)
		}
	}
	for id := range s.tunnelSubscriptions {
		targets = append(targets, id)
	}
	s.mu.Unlock()
	for _, id := range targets {
		_ = sink.SendText()
	}
	s.storeCall()
	_ = os.Remove("cache")
	s.broadcastSomething()
}
func (s *Server) providerCatalogSnapshotThenWrite() {
	s.providerCatalogMu.Lock()
	current := s.providerCatalogCacheClosed
	s.providerCatalogMu.Unlock()
	if !current {
		_ = home.WriteAtomic("x", nil, 0600)
		s.broadcastSomething()
	}
}
func (s *Server) stripeSnapshotThenSend(sink frameSink) {
	mu := s.diffDeliveryLock("sub")
	mu.Lock()
	sent := s.labelSubscribers
	mu.Unlock()
	_ = sent
	_ = sink.SendText()
}
func (s *Server) labelLockSnapshotThenSend() {
	s.labelSubscribersMu.Lock()
	targets := s.labelSubscribers
	s.labelSubscribersMu.Unlock()
	_ = targets
	_ = os.WriteFile("x", nil, 0600)
}
`,
	}
	if violations := findLockedIOCalls(t, sources); len(violations) > 0 {
		t.Fatalf("snapshot-then-unlock should be allowed, got %#v", violations)
	}
}

func TestLockedIOGuardHandlesControlFlow(t *testing.T) {
	sources := map[string]string{
		"server.go": `package server
type Server struct { mu sync.Mutex; store store }
func (s *Server) earlyReturnUnlocks() {
	s.mu.Lock()
	if s.store == nil {
		s.mu.Unlock()
		return
	}
	_ = s.store.UpsertAgent()
	s.mu.Unlock()
}
func (s *Server) deferKeepsLockHeld() {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = os.Remove("x")
}
func (s *Server) goClosureRunsAfterUnlock(sink frameSink) {
	s.mu.Lock()
	sinks := []frameSink{sink}
	s.mu.Unlock()
	go func() {
		_ = sinks[0].SendText()
	}()
}
`,
	}
	violations := findLockedIOCalls(t, sources)
	foundEarly := false
	foundDefer := false
	for _, violation := range violations {
		if violation.Function == "earlyReturnUnlocks" && violation.Call == "s.store.UpsertAgent" {
			foundEarly = true
		}
		if violation.Function == "deferKeepsLockHeld" && violation.Call == "os.Remove" {
			foundDefer = true
		}
		if violation.Function == "goClosureRunsAfterUnlock" {
			t.Fatalf("goroutine closure should not be treated as running under the lock: %#v", violation)
		}
	}
	if !foundEarly || !foundDefer {
		t.Fatalf("control-flow violations missing: early=%v defer=%v got=%#v", foundEarly, foundDefer, violations)
	}
}

func TestNoBlockingCallsUnderStateLocks(t *testing.T) {
	sources := readGoSourcesForLockGuard(t, ".")
	for path, source := range readGoSourcesForLockGuard(t, filepath.Join("..", "workspace", "directorysync")) {
		sources[filepath.ToSlash(filepath.Join("..", "workspace", "directorysync", filepath.Base(path)))] = source
	}
	violations := findLockedIOCalls(t, sources)
	seen := map[string]bool{}
	var unexpected []string
	for _, violation := range violations {
		key := violation.key()
		seen[key] = true
		if _, ok := lockedIOAllowlist[key]; !ok {
			unexpected = append(unexpected, violation.File+":"+strconv.Itoa(violation.Line)+" "+violation.Function+" holds "+violation.Lock+" while calling "+violation.Call+" ("+violation.Categories+")")
		}
	}
	if len(unexpected) > 0 {
		t.Fatalf("blocking calls while holding state locks:\n  %s", strings.Join(unexpected, "\n  "))
	}
	var stale []string
	for key := range lockedIOAllowlist {
		if !seen[key] {
			stale = append(stale, key)
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Fatalf("stale lock I/O allowlist entries (remove them):\n  %s", strings.Join(stale, "\n  "))
	}
}

// The checkout tracker must not reintroduce a shared subscription stripe: each subscription owns
// its sender queue so a slow pane cannot block unrelated panes.
func TestCheckoutTrackerHasNoSharedDeliveryStripe(t *testing.T) {
	for path, source := range readGoSourcesForLockGuard(t, ".") {
		if strings.Contains(source, "diffDeliveryLock") {
			t.Fatalf("%s still has a shared delivery stripe lock", path)
		}
	}
}

// The three C4 exceptions that covered delivery under the stripe lock are fixed by the sender
// queue; they must not be restored in the allowlist.
func TestDeliverDiffUpdateHasNoBlockingIOExceptions(t *testing.T) {
	for key := range lockedIOAllowlist {
		if strings.Contains(key, "deliverDiffUpdate") {
			t.Fatalf("deliverDiffUpdate still has a blocking I/O exception: %s", key)
		}
	}
}
