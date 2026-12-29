package server

import (
	"net"
	"testing"
)

func TestServicePortAllocatorStableAndDistinct(t *testing.T) {
	a := newServicePortAllocator()
	first := &workspaceScript{WorkspaceID: "a", Name: "dev"}
	next := &workspaceScript{WorkspaceID: "a", Name: "dev"}
	sibling := &workspaceScript{WorkspaceID: "a", Name: "api"}
	port, err := a.Allocate(first, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	first.Port = port
	other, err := a.Allocate(sibling, 0, port)
	if err != nil {
		t.Fatal(err)
	}
	if other == port {
		t.Fatalf("sibling allocation: %d", other)
	}
	a.release(first, first.Port)
	next.Port, err = a.Allocate(next, 0, port)
	if err != nil {
		t.Fatal(err)
	}
	if next.Port != port {
		t.Fatalf("restart: %d", next.Port)
	}
	a.release(first, first.Port)
	if _, err := a.Allocate(&workspaceScript{WorkspaceID: "b", Name: "dev"}, port, 0); err == nil {
		t.Fatal("stale release dropped restart reservation")
	}
}

func TestServicePortAllocatorHonoursRequested(t *testing.T) {
	a := newServicePortAllocator()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	entry := &workspaceScript{WorkspaceID: "a", Name: "dev"}
	if _, err := a.Allocate(entry, port, 0); err == nil {
		t.Fatal("explicit port in use")
	}
	if _, err := a.AllocateFromRange(entry, PortRange{port, port}, port); err == nil {
		t.Fatal("occupied single-port range")
	}
	other, err := a.Allocate(entry, 0, port)
	if err != nil {
		t.Fatal(err)
	}
	if other == port {
		t.Fatalf("occupied preference: %d", other)
	}
}
