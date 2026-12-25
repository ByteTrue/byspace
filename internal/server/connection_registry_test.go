package server

import (
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/authz"
)

func TestPrincipalSnapshotCopiesMutableInputs(t *testing.T) {
	permissions := []string{"workspace.read"}
	scope := &sessionAccessScope{ProjectIDs: []string{"project-a"}, PathPrefixes: []string{"/tmp/a"}}
	principal := newPrincipal("alice", "alice", "Alice", "cred-1", "device_key", permissions, scope)
	permissions[0] = "daemon.manage"
	scope.ProjectIDs[0] = "project-b"

	snapshot := principal.Snapshot()
	if snapshot.ID() != "alice" || snapshot.AccountID() != "alice" {
		t.Fatalf("principal identity = %q/%q, want alice/alice", snapshot.ID(), snapshot.AccountID())
	}
	if got := snapshot.Permissions(); len(got) != 1 || got[0] != "workspace.read" {
		t.Fatalf("principal permissions = %#v, want copied workspace.read", got)
	}
	if got := snapshot.Scope(); got == nil || len(got.ProjectIDs) != 1 || got.ProjectIDs[0] != "project-a" {
		t.Fatalf("principal scope = %#v, want copied project-a", got)
	}
	if !snapshot.Authorization().Has("workspace.read") || snapshot.Authorization().Has("daemon.manage") {
		t.Fatal("principal authorization was changed through mutable input")
	}

	returned := snapshot.Permissions()
	returned[0] = "daemon.manage"
	if !snapshot.Authorization().Has("workspace.read") {
		t.Fatal("principal permissions leaked through accessor")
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
}
