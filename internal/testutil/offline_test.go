package testutil

import (
	"context"
	"errors"
	"net"
	"testing"
)

func TestRefusalPrecedesDial(t *testing.T) {
	calls := 0
	reached := errors.New("instrument reached")
	probe := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		calls++
		return nil, reached
	}
	const target = "192.0.2.1:443"
	if _, err := probe(t.Context(), "tcp", target); err != reached || calls != 1 {
		t.Fatal("insensitive control")
	}
	dial := loopbackOnly{}.Wrap(probe)
	for _, addr := range []string{target, "[2001:db8::1]:80", "fixture.invalid:80", "localhost.invalid:80", "0.0.0.0:80", "[::]:80", "10.0.0.1:80", "bad"} {
		if _, err := dial(t.Context(), "tcp", addr); err != ErrOffline || calls != 1 {
			t.Error("external destination reached dialer")
		}
	}
	for _, addr := range []string{"127.1.2.3:80", "[::1]:80", "localhost:80"} {
		if _, err := dial(t.Context(), "tcp", addr); err != reached {
			t.Error("loopback blocked")
		}
	}
}
