package tray

import "testing"

func TestTrayRecognizesNamedPipeAddressCaseInsensitively(t *testing.T) {
	for _, addr := range []string{
		`\\.\pipe\byspace-owner-abc`,
		`\\.\PIPE\byspace-owner-ABC`,
		`\\.\Pipe\BySpace-Owner-AbC`,
	} {
		got, ok := daemonSocketPath(addr)
		if !ok || got != addr {
			t.Fatalf("daemonSocketPath(%q) = %q, %v; want it recognized as a named pipe", addr, got, ok)
		}
	}
	if got, ok := daemonSocketPath("127.0.0.1:6777"); ok || got != "" {
		t.Fatalf("daemonSocketPath(host:port) = %q, %v; want a TCP address", got, ok)
	}
}
