package server

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

func TestPrincipalSnapshotCopiesMutableInputs(t *testing.T) {
	permissions := []string{"workspace.read"}
	scope := &sessionAccessScope{ProjectIDs: []string{"project-a"}, PathPrefixes: []string{"/tmp/a"}}
	ceiling := []string{"workspace.read", "workspace.write"}
	device := &provenDeviceIdentity{PublicKeyB64: "device-key", Label: "Laptop", ClientType: "browser"}
	principal := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", permissions, scope).
		withPermissionCeiling(ceiling).
		withProvenDevice(device)
	permissions[0] = "daemon.manage"
	scope.ProjectIDs[0] = "project-b"
	ceiling[0] = "daemon.manage"
	device.PublicKeyB64 = "mutated"

	snapshot := principal.Snapshot()
	if snapshot.ID() != "alice" || snapshot.AccountID() != "alice" {
		t.Fatalf("principal identity = %q/%q, want alice/alice", snapshot.ID(), snapshot.AccountID())
	}
	if got := snapshot.Permissions(); len(got) != 1 || got[0] != "workspace.read" {
		t.Fatalf("principal permissions = %#v, want copied workspace.read", got)
	}
	if got := snapshot.PermissionCeiling(); len(got) != 2 || got[0] != "workspace.read" || got[1] != "workspace.write" {
		t.Fatalf("principal ceiling = %#v, want copied workspace.read/workspace.write", got)
	}
	if got := snapshot.Scope(); got == nil || len(got.ProjectIDs) != 1 || got.ProjectIDs[0] != "project-a" {
		t.Fatalf("principal scope = %#v, want copied project-a", got)
	}
	if got := snapshot.ProvenDevice(); got == nil || got.PublicKeyB64 != "device-key" {
		t.Fatalf("principal device = %#v, want copied device-key", got)
	}
	if !snapshot.Authorization().Has("workspace.read") || snapshot.Authorization().Has("daemon.manage") {
		t.Fatal("principal authorization was changed through mutable input")
	}

	returnedPermissions := snapshot.Permissions()
	returnedPermissions[0] = "daemon.manage"
	returnedScope := snapshot.Scope()
	returnedScope.ProjectIDs[0] = "project-c"
	returnedCeiling := snapshot.PermissionCeiling()
	returnedCeiling[0] = "daemon.manage"
	returnedDevice := snapshot.ProvenDevice()
	returnedDevice.PublicKeyB64 = "changed"
	if !snapshot.Authorization().Has("workspace.read") ||
		snapshot.Scope().ProjectIDs[0] != "project-a" ||
		snapshot.PermissionCeiling()[0] != "workspace.read" ||
		snapshot.ProvenDevice().PublicKeyB64 != "device-key" {
		t.Fatal("principal state leaked through accessor")
	}

	unbounded := newPrincipal("bob", "bob", "", "", "", permissions, nil)
	if unbounded.PermissionCeiling() != nil {
		t.Fatalf("unbounded ceiling = %#v, want nil", unbounded.PermissionCeiling())
	}
	bob := newPrincipal("bob", "bob", "Bob", "cred-2", "device_key", []string{"workspace.read"}, nil).
		withPermissionCeiling([]string{"workspace.read"})
	updated := bob.withPermissions([]string{"workspace.read", "workspace.write", "daemon.read"})
	if got := updated.Permissions(); len(got) != 1 || got[0] != "workspace.read" {
		t.Fatalf("capped permissions = %#v, want workspace.read", got)
	}
	if got := bob.Permissions(); len(got) != 1 || got[0] != "workspace.read" {
		t.Fatalf("original principal mutated by withPermissions: %#v", got)
	}
	relabelled := bob.withAccountLabel("Robert").withCredential("cred-3", "password")
	if relabelled.AccountLabel() != "Robert" || relabelled.CredentialID() != "cred-3" || relabelled.AuthMethod() != "password" {
		t.Fatalf("updated identity = %#v", relabelled)
	}
	if bob.AccountLabel() != "Bob" || bob.CredentialID() != "cred-2" || bob.AuthMethod() != "device_key" {
		t.Fatalf("identity update mutated original principal: %#v", bob)
	}
}

func TestConnectionRegistryDetachIsIdempotentAndSnapshotsContext(t *testing.T) {
	registry := newConnectionRegistry()
	sink := &recordingSink{}
	var calls atomic.Int32
	principal := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", authz.OwnerPermissions(), nil)
	if !registry.register(sink, NewSessionContext(principal)) {
		t.Fatal("register returned false")
	}
	if !registry.track(sink, func() { calls.Add(1) }) {
		t.Fatal("track returned false")
	}

	ctx, ok := registry.snapshot(sink)
	if !ok || ctx.Principal().ID() != "alice" {
		t.Fatalf("snapshot = %#v, %v", ctx, ok)
	}
	ctx.Principal().Permissions()[0] = "bogus"
	again, ok := registry.snapshot(sink)
	if !ok || !again.Principal().Authorization().Has("daemon.read") {
		t.Fatal("registry returned mutable principal state")
	}

	callbacks := registry.detach(sink)
	for _, callback := range callbacks {
		callback()
	}
	if len(registry.detach(sink)) != 0 {
		t.Fatal("second detach returned callbacks")
	}
	if calls.Load() != 1 {
		t.Fatalf("cleanup callbacks = %d, want one", calls.Load())
	}
	if _, ok := registry.snapshot(sink); ok {
		t.Fatal("detached sink still has a context")
	}
}

func TestSetSinkPermissionsCopiesSliceAndUpdatesPrincipal(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	srv.connectionRegistry.register(sink, NewSessionContext(newPrincipal("alice", "alice", "", "", "", nil, nil)))
	permissions := []string{"workspace.read"}
	srv.SetSinkPermissions(sink, permissions)
	permissions[0] = "daemon.manage"
	if !srv.authorizationForSink(sink).Has("workspace.read") || srv.authorizationForSink(sink).Has("daemon.manage") {
		t.Fatal("SetSinkPermissions retained caller-owned slice")
	}

	unregistered := &recordingSink{}
	srv.mu.Lock()
	if srv.sinkPermissionCeilings == nil {
		srv.sinkPermissionCeilings = make(map[frameSink][]string)
	}
	srv.sinkPermissionCeilings[unregistered] = []string{"workspace.read"}
	srv.mu.Unlock()
	srv.SetSinkPermissions(unregistered, []string{"workspace.read", "workspace.write"})
	if got := srv.authorizationForSink(unregistered).List(); len(got) != 1 || got[0] != "workspace.read" {
		t.Fatalf("unregistered sink permissions = %v, want ceiling workspace.read", got)
	}
}

func TestRequestSessionSnapshotStaysStableAcrossPolicyChanges(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	scope := &sessionAccessScope{WorkspaceIDs: []string{"ws-a"}}
	base := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", []string{"workspace.read"}, scope)
	if !srv.connectionRegistry.register(sink, NewSessionContext(base)) {
		t.Fatal("register returned false")
	}
	requestSnapshot := srv.sessionContextForSink(sink)
	ctx := withRequestSessionContext(context.Background(), requestSnapshot)

	updated := base.withPermissions([]string{"workspace.read", "workspace.write"}).withScope(nil).withAccountLabel("Renamed")
	if _, ok := srv.connectionRegistry.updatePrincipal(sink, func(Principal) Principal { return updated }); !ok {
		t.Fatal("updatePrincipal returned false")
	}

	if requestAuth := srv.authorizationForRequest(ctx, sink); !requestAuth.Has("workspace.read") || requestAuth.Has("workspace.write") {
		t.Fatalf("request authorization = %v, want only the admitted workspace.read", requestAuth.List())
	}
	if currentAuth := srv.authorizationForSink(sink); !currentAuth.Has("workspace.write") {
		t.Fatalf("current authorization = %v, want updated workspace.write", currentAuth.List())
	}
	if requestScope := srv.sinkScopeForRequest(ctx, sink); requestScope == nil || len(requestScope.WorkspaceIDs) != 1 || requestScope.WorkspaceIDs[0] != "ws-a" {
		t.Fatalf("request scope = %#v, want ws-a", requestScope)
	}
	if currentScope := srv.sinkScope(sink); currentScope != nil {
		t.Fatalf("current scope = %#v, want cleared", currentScope)
	}
	caller := srv.callerForRequest(ctx, sink)
	if caller.AccountID != "alice" || len(caller.Permissions) != 1 || caller.Permissions[0] != "workspace.read" {
		t.Fatalf("request caller = %+v, want snapshot identity", caller)
	}
	if _, ok := srv.scopeOutboundMessageForRequest(ctx, sink, "future_resource_event", map[string]any{}); ok {
		t.Fatal("scoped request received an unknown outbound event after its scope was cleared")
	}
	if _, ok := srv.scopeOutboundMessage(sink, "future_resource_event", map[string]any{}); !ok {
		t.Fatal("current unscoped connection lost general outbound events")
	}
}

func TestDetachedConnectionHasNoAuthority(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	principal := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", authz.OwnerPermissions(), &sessionAccessScope{WorkspaceIDs: []string{"ws-a"}})
	if !srv.connectionRegistry.register(sink, NewSessionContext(principal)) {
		t.Fatal("register returned false")
	}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	srv.cleanupConnection(sink)

	if got := srv.authorizationForSink(sink).List(); len(got) != 0 {
		t.Fatalf("detached sink authority = %v, want none", got)
	}
	if scope := srv.sinkScope(sink); scope != nil {
		t.Fatalf("detached sink scope = %#v, want nil", scope)
	}
	if caller := srv.callerForSink(sink); caller.AccountID != "" || len(caller.Permissions) != 0 {
		t.Fatalf("detached caller = %+v, want empty", caller)
	}
	if _, ok := srv.connectionRegistry.snapshot(sink); ok {
		t.Fatal("detached sink still has a session context")
	}
}

func TestAccountUpdatesKeepPrincipalSnapshotConsistent(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	principal := newPrincipal("alice", "alice", "Old", "", "unprotected", []string{"workspace.read"}, nil)
	if !srv.connectionRegistry.register(sink, newAdmittedSessionContext(principal)) {
		t.Fatal("register returned false")
	}
	session := &connectedClientSession{
		SessionID: "sess_alice", AccountID: "alice", AccountLabel: "Old",
		AuthMethod: "unprotected", Permissions: []string{"workspace.read"},
		Sinks: map[frameSink]bool{sink: true},
	}
	srv.mu.Lock()
	if srv.sinkAuthMethods == nil {
		srv.sinkAuthMethods = make(map[frameSink]string)
	}
	if srv.sinkTransports == nil {
		srv.sinkTransports = make(map[frameSink]string)
	}
	srv.connections[sink] = true
	srv.sinkClients[sink] = session
	srv.clientSessions[session.SessionID] = session
	srv.sinkAccountIDs[sink] = "alice"
	srv.sinkAuthMethods[sink] = "unprotected"
	srv.sinkTransports[sink] = "direct"
	srv.mu.Unlock()

	srv.applyAccountDirectoryUpdate("alice", "New", []string{"workspace.read", "workspace.write"})
	snapshot, ok := srv.connectionRegistry.snapshot(sink)
	if !ok {
		t.Fatal("connection context disappeared after account update")
	}
	updated := snapshot.Principal()
	if updated.AccountLabel() != "New" {
		t.Fatalf("principal account label = %q, want New", updated.AccountLabel())
	}
	if got := updated.Permissions(); len(got) != 2 || got[0] != "workspace.read" || got[1] != "workspace.write" {
		t.Fatalf("principal permissions = %#v, want workspace.read/workspace.write", got)
	}
	if caller := srv.callerForSink(sink); caller.AccountID != "alice" || len(caller.Permissions) != 2 {
		t.Fatalf("caller after account update = %+v", caller)
	}

	srv.adoptSinkCredential(sink, "cred-new")
	snapshot, ok = srv.connectionRegistry.snapshot(sink)
	if !ok {
		t.Fatal("connection context disappeared after credential adoption")
	}
	updated = snapshot.Principal()
	if updated.CredentialID() != "cred-new" || updated.AuthMethod() != "device_key" {
		t.Fatalf("principal credential = %q auth=%q, want cred-new/device_key", updated.CredentialID(), updated.AuthMethod())
	}
}

type cancelBlockingSink struct {
	entered chan struct{}
	done    chan error
	once    sync.Once
}

func newCancelBlockingSink() *cancelBlockingSink {
	return &cancelBlockingSink{
		entered: make(chan struct{}),
		done:    make(chan error, 1),
	}
}

func (s *cancelBlockingSink) SendText(ctx context.Context, _ string) error {
	s.once.Do(func() { close(s.entered) })
	<-ctx.Done()
	s.done <- ctx.Err()
	return ctx.Err()
}

func (s *cancelBlockingSink) SendBinary(context.Context, []byte) error { return nil }
func (s *cancelBlockingSink) Close(websocket.StatusCode, string) error { return nil }

func TestDisconnectDuringShutdownCancelsConnectionAfterRPCDrain(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := newCancelBlockingSink()
	srv.connectionRegistry.register(sink, NewSessionContext(Principal{}))
	inbound := srv.openInboundSession(t.Context(), sink)
	srv.cancelInboundHandlers()
	if inbound.rpcCtx.Err() == nil || inbound.connectionCtx.Err() != nil {
		t.Fatal("shutdown must cancel RPCs and allow connected Skills to drain")
	}
	srv.cleanupConnection(sink)
	if inbound.connectionCtx.Err() == nil {
		t.Fatal("disconnected Skills lost their cancellation owner")
	}
}

func TestCleanupCancelsActiveRequestOnSingleExitPath(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := newCancelBlockingSink()
	principal := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", authz.OwnerPermissions(), nil)
	if !srv.connectionRegistry.register(sink, newAdmittedSessionContext(principal)) {
		t.Fatal("register returned false")
	}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	var callbackCalls atomic.Int32
	if !srv.connectionRegistry.track(sink, func() { callbackCalls.Add(1) }) {
		t.Fatal("track returned false")
	}
	inbound := srv.openInboundSession(context.Background(), sink)
	if inbound == nil {
		t.Fatal("openInboundSession returned nil")
	}
	inbound.dispatch(json.RawMessage(`{"type":"ping","requestId":"cancel_ping"}`))
	select {
	case <-sink.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach the blocking send")
	}

	srv.cleanupConnection(sink)
	select {
	case err := <-sink.done:
		if err == nil {
			t.Fatal("active request was not canceled by connection cleanup")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("active request was not canceled by connection cleanup")
	}
	inbound.wait()
	if callbackCalls.Load() != 1 {
		t.Fatalf("cleanup callbacks = %d, want once", callbackCalls.Load())
	}
	if _, ok := srv.connectionRegistry.snapshot(sink); ok {
		t.Fatal("cleaned sink still has a session context")
	}
	if held := servedSinkResources(srv, sink); len(held) != 0 {
		t.Fatalf("cancelled sink still holds resources: %v", held)
	}
}

func TestCleanupConnectionRunsTrackedSubscriptionsOnce(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	principal := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", authz.OwnerPermissions(), nil)
	if !srv.connectionRegistry.register(sink, NewSessionContext(principal)) {
		t.Fatal("register returned false")
	}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	var registryCalls atomic.Int32
	if !srv.connectionRegistry.track(sink, func() { registryCalls.Add(1) }) {
		t.Fatal("track returned false")
	}
	probeDone := make(chan struct{})
	var terminalCalls atomic.Int32
	if !srv.registerTerminalSubscription(sink, "term_1", func() {
		if terminalCalls.Add(1) == 1 {
			close(probeDone)
		}
	}) {
		t.Fatal("registerTerminalSubscription returned false")
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.cleanupConnection(sink)
		}()
	}
	wg.Wait()
	select {
	case <-probeDone:
	default:
		t.Fatal("terminal cleanup callback did not run")
	}
	if registryCalls.Load() != 1 || terminalCalls.Load() != 1 {
		t.Fatalf("cleanup callbacks = registry %d terminal %d, want once each", registryCalls.Load(), terminalCalls.Load())
	}
	if held := servedSinkResources(srv, sink); len(held) != 0 {
		t.Fatalf("cleaned sink still holds resources: %v", held)
	}
}
