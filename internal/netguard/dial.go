// Package netguard supplies a process-wide dial policy port for private
// transports that cannot use http.DefaultTransport (proxy or timeout policy).
package netguard

import (
	"context"
	"net"
	"sync/atomic"
)

type Dial func(context.Context, string, string) (net.Conn, error)
type Policy interface {
	Wrap(Dial) Dial
}

var installed atomic.Pointer[Policy]

// Install is a one-way restriction for isolated processes, before dispatch.
// With no policy, callers keep the original dialer, including nil for HTTP.
func Install(policy Policy) {
	if !installed.CompareAndSwap(nil, &policy) {
		panic("dial policy already installed")
	}
}

func Wrap(dial Dial) Dial {
	if policy := installed.Load(); policy != nil {
		return (*policy).Wrap(dial)
	}
	return dial
}
