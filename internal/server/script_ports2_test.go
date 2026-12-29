package server

import (
	"net"
	"os"
	"runtime"
	"testing"
)

func TestParsePortRange(t *testing.T) {
	r, err := ParsePortRange("3000-3010")
	if err != nil || r.Start != 3000 || r.End != 3010 {
		t.Fatalf("range: %+v %v", r, err)
	}
	// A single port is a range of one.
	r, err = ParsePortRange("8080")
	if err != nil || r.Start != 8080 || r.End != 8080 {
		t.Fatalf("single: %+v %v", r, err)
	}
	for _, bad := range []string{"", "abc", "10-5", "0-10", "1-70000", "-", "1-"} {
		if _, err := ParsePortRange(bad); err == nil {
			t.Fatalf("%q should have been rejected", bad)
		}
	}
}

func TestAllocateFromRangeExhausted(t *testing.T) {
	a := newServicePortAllocator()
	port, err := pickFreePort()
	if err != nil {
		t.Fatal(err)
	}
	window := PortRange{Start: port, End: port}
	first := &workspaceScript{WorkspaceID: "a", Name: "dev"}
	second := &workspaceScript{WorkspaceID: "b", Name: "dev"}
	first.Port, err = a.AllocateFromRange(first, window, 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Port != port {
		t.Fatalf("first allocation: %d", first.Port)
	}
	if _, err := a.AllocateFromRange(second, window, 0); err == nil {
		t.Fatal("expected exhaustion before bind")
	}
	a.release(first, first.Port)
	second.Port, err = a.AllocateFromRange(second, window, 0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Port != port {
		t.Fatalf("second allocation: %d", second.Port)
	}
	a.release(first, first.Port)
	if _, err := a.AllocateFromRange(first, window, 0); err == nil {
		t.Fatal("stale release lost the new owner")
	}
}

func TestAllocatePortFromScriptHelper(_ *testing.T) {
	if os.Getenv("BYSPACE_TEST_PORT_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg != "--" || i+1 >= len(os.Args) {
			continue
		}
		if os.Args[i+1] == "fail" {
			os.Exit(3)
		}
		_, _ = os.Stdout.WriteString(os.Args[i+1])
		os.Exit(0)
	}
	os.Exit(2)
}

func portScriptHelperCommand(argument string) string {
	if runtime.GOOS == "windows" {
		return "& $env:BYSPACE_TEST_PORT_BINARY '-test.run=^TestAllocatePortFromScriptHelper$' -- " + argument
	}
	return "\"$BYSPACE_TEST_PORT_BINARY\" '-test.run=^TestAllocatePortFromScriptHelper$' -- " + argument
}

// The script's output is untrusted and becomes a bind port.
func TestAllocatePortFromScriptValidates(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_TEST_PORT_HELPER", "1")
	t.Setenv("BYSPACE_TEST_PORT_BINARY", executable)
	scratch := t.TempDir()
	if p, err := AllocatePortFromScript(t.Context(), portScriptHelperCommand("4321"), scratch, "web", "w1", "main"); err != nil || p != 4321 {
		t.Fatalf("got %d %v", p, err)
	}
	if _, err := AllocatePortFromScript(t.Context(), portScriptHelperCommand("99999"), scratch, "web", "w1", "main"); err == nil {
		t.Fatal("out-of-range port must be rejected")
	}
	if _, err := AllocatePortFromScript(t.Context(), portScriptHelperCommand("hello"), scratch, "web", "w1", "main"); err == nil {
		t.Fatal("non-numeric output must be rejected")
	}
	if _, err := AllocatePortFromScript(t.Context(), portScriptHelperCommand("fail"), scratch, "web", "w1", "main"); err == nil {
		t.Fatal("a failing script must be reported")
	}
}

func TestAllocateFromRangeSkipsReservation(t *testing.T) {
	a := newServicePortAllocator()
	// Hold one ephemeral port while finding a distinct second candidate.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	left := ln.Addr().(*net.TCPAddr).Port
	right, err := pickFreePort()
	ln.Close()
	if err != nil {
		t.Fatal(err)
	}
	window := PortRange{Start: min(left, right), End: max(left, right)}
	first, err := a.AllocateFromRange(&workspaceScript{Name: "api"}, window, 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.AllocateFromRange(&workspaceScript{Name: "web"}, window, 0)
	if err != nil {
		t.Fatal(err)
	}
	advanced := second > first && second <= window.End
	if !advanced {
		t.Fatalf("range failed to advance past %d: got %d", first, second)
	}
}
