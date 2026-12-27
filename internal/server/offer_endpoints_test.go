package server

import "testing"

func TestIsWildcardAndLoopback(t *testing.T) {
	for _, host := range []string{"0.0.0.0", "::", "[::]", "0:0:0:0:0:0:0:0", "[0:0:0:0:0:0:0:0]"} {
		if !IsWildcardListenHost(host) {
			t.Fatalf("%q should be wildcard", host)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost", "::1", "[::1]", "0:0:0:0:0:0:0:1"} {
		if !IsLoopbackHost(host) {
			t.Fatalf("%q should be loopback", host)
		}
	}
	if IsWildcardListenHost("192.168.1.10") || IsLoopbackHost("192.168.1.10") {
		t.Fatal("a LAN address is neither")
	}
}
