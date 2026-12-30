package server

import (
	"context"
	"slices"
	"sync"

	"github.com/ByteTrue/byspace/internal/authz"
)

// Principal is the authenticated actor attached to one connection. Its state is immutable
// after construction. Accessors return copies so request handlers cannot accidentally widen a
// connection by retaining or mutating an admission slice.
type Principal struct {
	id                string
	accountID         string
	accountLabel      string
	credentialID      string
	authMethod        string
	permissions       []string
	permissionCeiling []string
	provenDevice      *provenDeviceIdentity
	scope             *sessionAccessScope
}

func newPrincipal(id, accountID, accountLabel, credentialID, authMethod string, permissions []string, scope *sessionAccessScope) Principal {
	return Principal{
		id:           id,
		accountID:    accountID,
		accountLabel: accountLabel,
		credentialID: credentialID,
		authMethod:   authMethod,
		permissions:  clonePermissionList(permissions),
		scope:        cloneSessionAccessScope(scope),
	}
}

func (p Principal) Snapshot() Principal {
	p.permissions = clonePermissionList(p.permissions)
	p.permissionCeiling = cloneOptionalPermissionList(p.permissionCeiling)
	p.scope = cloneSessionAccessScope(p.scope)
	if p.provenDevice != nil {
		device := *p.provenDevice
		p.provenDevice = &device
	}
	return p
}

func (p Principal) ID() string            { return p.id }
func (p Principal) AccountID() string     { return p.accountID }
func (p Principal) AccountLabel() string  { return p.accountLabel }
func (p Principal) CredentialID() string  { return p.credentialID }
func (p Principal) AuthMethod() string    { return p.authMethod }
func (p Principal) Permissions() []string { return clonePermissionList(p.permissions) }
func (p Principal) PermissionCeiling() []string {
	return cloneOptionalPermissionList(p.permissionCeiling)
}
func (p Principal) Scope() *sessionAccessScope { return cloneSessionAccessScope(p.scope) }
func (p Principal) ProvenDevice() *provenDeviceIdentity {
	if p.provenDevice == nil {
		return nil
	}
	device := *p.provenDevice
	return &device
}

func (p Principal) Authorization() *authz.Authorization { return authz.New(p.permissions) }

func (p Principal) withPermissions(permissions []string) Principal {
	p = p.Snapshot()
	p.permissions = clonePermissionList(permissions)
	if p.permissionCeiling != nil {
		p.permissions = intersectHostPermissions(p.permissionCeiling, p.permissions)
	}
	return p
}

func (p Principal) withPermissionCeiling(ceiling []string) Principal {
	p = p.Snapshot()
	p.permissionCeiling = cloneOptionalPermissionList(ceiling)
	return p
}

func (p Principal) withScope(scope *sessionAccessScope) Principal {
	p = p.Snapshot()
	p.scope = cloneSessionAccessScope(scope)
	return p
}

func (p Principal) withAccountLabel(label string) Principal {
	p = p.Snapshot()
	p.accountLabel = label
	return p
}

func (p Principal) withCredential(credentialID, authMethod string) Principal {
	p = p.Snapshot()
	p.credentialID = credentialID
	p.authMethod = authMethod
	return p
}

func (p Principal) withProvenDevice(device *provenDeviceIdentity) Principal {
	p = p.Snapshot()
	if device == nil {
		p.provenDevice = nil
		return p
	}
	copied := *device
	p.provenDevice = &copied
	return p
}

// SessionContext is the connection-lifetime context. A request obtains a value snapshot through
// Snapshot before doing work, so policy changes replace the connection context without racing an
// in-flight request or exposing mutable slices to it.
type SessionContext struct {
	revoked   chan struct{}
	principal Principal
	admitted  bool
}

func NewSessionContext(principal Principal) *SessionContext {
	return &SessionContext{principal: principal.Snapshot()}
}

func newAdmittedSessionContext(principal Principal) *SessionContext {
	return &SessionContext{principal: principal.Snapshot(), admitted: true}
}

func (c *SessionContext) Snapshot() SessionContext {
	if c == nil {
		return SessionContext{}
	}
	return SessionContext{principal: c.principal.Snapshot(), admitted: c.admitted, revoked: c.revoked}
}

func (c *SessionContext) Principal() Principal {
	if c == nil {
		return Principal{}
	}
	return c.principal.Snapshot()
}

func (c *SessionContext) Admitted() bool { return c != nil && c.admitted }

type requestSessionContextKey struct{}

func withRequestSessionContext(ctx context.Context, snapshot SessionContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestSessionContextKey{}, snapshot.Snapshot())
}

func requestSessionContextFrom(ctx context.Context) (SessionContext, bool) {
	if ctx == nil {
		return SessionContext{}, false
	}
	snapshot, ok := ctx.Value(requestSessionContextKey{}).(SessionContext)
	if !ok {
		return SessionContext{}, false
	}
	return snapshot.Snapshot(), true
}

type connectionRecord struct {
	terminals map[uint8]terminalAddress
	delivery  chan struct{}
	detached  chan struct{}
	context   SessionContext
	cleanups  []func()
}

// connectionRegistry is the single lifetime owner for connection contexts and callbacks. It
// deliberately invokes callbacks after releasing its mutex. Detach is idempotent, which lets
// physical sockets, virtual host channels and eviction paths all converge on one close path.
type connectionRegistry struct {
	mu          sync.Mutex
	entries     map[frameSink]*connectionRecord
	initialized bool
}

func newConnectionRegistry() *connectionRegistry {
	return &connectionRegistry{entries: make(map[frameSink]*connectionRecord)}
}

func (r *connectionRegistry) hasRegistered() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.initialized
}

func (r *connectionRegistry) record(sink frameSink) *connectionRecord {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[sink]
}

func (r *connectionRegistry) register(sink frameSink, context *SessionContext) bool {
	if r == nil || sink == nil || context == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = make(map[frameSink]*connectionRecord)
	}
	r.initialized = true
	if _, exists := r.entries[sink]; exists {
		return false
	}
	snapshot := context.Snapshot()
	snapshot.revoked = make(chan struct{})
	r.entries[sink] = &connectionRecord{context: snapshot, delivery: make(chan struct{}, 1), detached: make(chan struct{})}
	return true
}

func (r *connectionRegistry) update(sink frameSink, context *SessionContext) bool {
	if r == nil || sink == nil || context == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[sink]
	if entry == nil {
		return false
	}
	close(entry.context.revoked)
	entry.context = context.Snapshot()
	entry.context.revoked = make(chan struct{})
	return true
}

func (r *connectionRegistry) updatePrincipal(sink frameSink, mutate func(Principal) Principal) (Principal, bool) {
	if r == nil || sink == nil || mutate == nil {
		return Principal{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[sink]
	if entry == nil {
		return Principal{}, false
	}
	principal := mutate(entry.context.principal.Snapshot()).Snapshot()
	close(entry.context.revoked)
	entry.context.revoked = make(chan struct{})
	entry.context.principal = principal
	return principal, true
}

func (r *connectionRegistry) snapshot(sink frameSink) (SessionContext, bool) {
	if r == nil || sink == nil {
		return SessionContext{}, false
	}
	r.mu.Lock()
	entry := r.entries[sink]
	if entry == nil {
		r.mu.Unlock()
		return SessionContext{}, false
	}
	snapshot := entry.context.Snapshot()
	r.mu.Unlock()
	return snapshot, true
}

func (r *connectionRegistry) track(sink frameSink, cleanup func()) bool {
	if r == nil || sink == nil || cleanup == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[sink]
	if entry == nil {
		return false
	}
	entry.cleanups = append(entry.cleanups, cleanup)
	return true
}

func (r *connectionRegistry) detach(sink frameSink) []func() {
	if r == nil || sink == nil {
		return nil
	}
	r.mu.Lock()
	entry := r.entries[sink]
	if entry == nil {
		r.mu.Unlock()
		return nil
	}
	delete(r.entries, sink)
	close(entry.context.revoked)
	close(entry.detached)
	callbacks := append([]func(){}, entry.cleanups...)
	r.mu.Unlock()
	return callbacks
}

func cloneSessionAccessScope(scope *sessionAccessScope) *sessionAccessScope {
	if scope == nil {
		return nil
	}
	return &sessionAccessScope{
		ProjectIDs:   slices.Clone(scope.ProjectIDs),
		WorkspaceIDs: slices.Clone(scope.WorkspaceIDs),
		PathPrefixes: slices.Clone(scope.PathPrefixes),
	}
}

func cloneOptionalPermissionList(permissions []string) []string {
	if permissions == nil {
		return nil
	}
	out := make([]string, len(permissions))
	copy(out, permissions)
	return out
}

func cloneProvenDevice(device *provenDeviceIdentity) *provenDeviceIdentity {
	if device == nil {
		return nil
	}
	copied := *device
	return &copied
}
