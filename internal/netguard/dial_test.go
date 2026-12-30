package netguard

import (
	"context"
	"errors"
	"net"
	"testing"
)

// Without TestMain, leave net/http defaults and custom dials untouched.
func TestUnrestrictedDialPort(t *testing.T) {
	if Wrap(nil) != nil {
		t.Fatal("changed the default HTTP dialer")
	}
	reached := errors.New("reached")
	dial := Wrap(func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "192.0.2.1:443" {
			t.Fatal("changed dial destination")
		}
		return nil, reached
	})
	if _, err := dial(t.Context(), "tcp", "192.0.2.1:443"); err != reached {
		t.Fatal("intercepted an unrestricted dial")
	}
}
