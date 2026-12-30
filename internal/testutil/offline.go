package testutil

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/ByteTrue/byspace/internal/netguard"
)

var ErrOffline = errors.New("ordinary tests may dial loopback only")

type loopbackOnly struct{}

func (loopbackOnly) Wrap(dial netguard.Dial) netguard.Dial {
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrOffline
		}
		if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
			// Never resolve even an allowed name through ambient DNS or hosts.
			host = "127.0.0.1"
			if network == "tcp6" {
				host = "::1"
			}
			address = net.JoinHostPort(host, port)
		}
		if !net.ParseIP(host).IsLoopback() {
			return nil, ErrOffline
		}
		return dial(ctx, network, address)
	}
}

// Offline runs once per test binary, before any helper dispatch. Keep the
// concrete Transport for callers that Clone it. Explicit fixture transports
// may still rewrite an endpoint to a local peer.
func Offline() {
	policy := loopbackOnly{}
	netguard.Install(policy)
	tr := http.DefaultTransport.(*http.Transport)
	tr.Proxy = nil
	tr.DialContext = policy.Wrap(tr.DialContext)
}
