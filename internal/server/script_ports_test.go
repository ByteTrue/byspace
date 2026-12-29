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
	if err != nil || other == port {
		t.Fatalf("sibling allocation: %d %v", other, err)
	}
	a.release(first)
	next.Port, err = a.Allocate(next, 0, port)
	if err != nil || next.Port != port {
		t.Fatalf("restart: %d %v", next.Port, err)
	}
	a.release(first)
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
	if err != nil || other == port {
		t.Fatalf("occupied preference: %d %v", other, err)
	}
}
